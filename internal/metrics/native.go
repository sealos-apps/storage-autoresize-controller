package metrics

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sealos-apps/storage-autoresize-controller/internal/observability"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SummaryReader fetches the kubelet's original, timestamped volume statistics.
type SummaryReader interface {
	Summary(context.Context, *core.Node) ([]byte, error)
}
type nativeSummary struct {
	Node struct {
		Name string `json:"nodeName"`
	} `json:"node"`
	Pods []struct {
		Ref     struct{ Name, Namespace, UID string } `json:"podRef"`
		Volumes []struct {
			Name      string                            `json:"name"`
			PVC       *struct{ Name, Namespace string } `json:"pvcRef"`
			Time      metav1.Time                       `json:"time"`
			Capacity  *uint64                           `json:"capacityBytes"`
			Available *uint64                           `json:"availableBytes"`
			Inodes    *uint64                           `json:"inodes"`
			Free      *uint64                           `json:"inodesFree"`
		} `json:"volume"`
	} `json:"pods"`
}
type nativeEntry struct {
	at       time.Time
	identity string
	bytes    int
	summary  nativeSummary
}

// NativeProvider joins current Kubernetes identities and shares bounded node
// snapshots. Cache size is limited to 64 nodes and 32MiB of source JSON.
type NativeProvider struct {
	Reader               client.Reader
	Client               SummaryReader
	TTL, MaxAge, MaxSkew time.Duration
	mu                   sync.Mutex
	cache                map[string]nativeEntry
	cacheBytes           int
}

func (p *NativeProvider) evict(key string) {
	p.cacheBytes -= p.cache[key].bytes
	delete(p.cache, key)
}
func (p *NativeProvider) summary(ctx context.Context, node *core.Node) (nativeSummary, error) {
	endpoint, err := kubeletEndpoint(node)
	if err != nil {
		return nativeSummary{}, err
	}
	identity := string(node.UID) + "/" + endpoint
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, e := range p.cache {
		if time.Since(e.at) >= p.TTL {
			p.evict(key)
		}
	}
	if e, ok := p.cache[node.Name]; ok {
		if e.identity == identity {
			return e.summary, nil
		}
		p.evict(node.Name)
	}
	b, err := p.Client.Summary(ctx, node)
	if err != nil {
		return nativeSummary{}, err
	}
	var s nativeSummary
	if len(b) > 16<<20 || json.Unmarshal(b, &s) != nil || s.Node.Name != node.Name {
		return s, fmt.Errorf("invalid kubelet summary identity or payload")
	}
	for len(p.cache) >= 64 || p.cacheBytes+len(b) > 32<<20 {
		key := ""
		var oldest time.Time
		for k, e := range p.cache {
			if key == "" || e.at.Before(oldest) {
				key = k
				oldest = e.at
			}
		}
		p.evict(key)
	}
	if p.cache == nil {
		p.cache = map[string]nativeEntry{}
	}
	p.cache[node.Name] = nativeEntry{at: time.Now(), identity: identity, bytes: len(b), summary: s}
	p.cacheBytes += len(b)
	return s, nil
}
func mounts(pod *core.Pod, pvc *core.PersistentVolumeClaim) []string {
	if pod.Status.Phase != core.PodRunning || !pod.DeletionTimestamp.IsZero() {
		return nil
	}
	var names []string
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == pvc.Name {
			names = append(names, v.Name)
		}
	}
	return names
}
func mountSet(pods *core.PodList, pvc *core.PersistentVolumeClaim) string {
	var keys []string
	for _, pod := range pods.Items {
		for _, name := range mounts(&pod, pvc) {
			keys = append(keys, fmt.Sprintf("%s/%s/%s/%s/%s/%s/%s", pod.Namespace, pod.Name, pod.UID, pod.Spec.NodeName, pod.CreationTimestamp.UTC().Format(time.RFC3339Nano), pod.Status.StartTime, name))
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, "\n")
}
func binding(pv *core.PersistentVolume, pvc *core.PersistentVolumeClaim) bool {
	r := pv.Spec.ClaimRef
	return pv.UID != "" && !pv.CreationTimestamp.IsZero() && pv.DeletionTimestamp.IsZero() && r != nil && r.UID == pvc.UID && r.Name == pvc.Name && r.Namespace == pvc.Namespace
}
func (p *NativeProvider) Volume(ctx context.Context, pvc *core.PersistentVolumeClaim, inodes bool) (out Volume, err error) {
	finish := observability.Operation(ctx, "native_volume_stats")
	defer func() { finish(err) }()
	if pvc.UID == "" || pvc.CreationTimestamp.IsZero() || pvc.Spec.VolumeName == "" {
		return out, fmt.Errorf("missing PVC binding identity")
	}
	pv := &core.PersistentVolume{}
	if err := p.Reader.Get(ctx, client.ObjectKey{Name: pvc.Spec.VolumeName}, pv); err != nil {
		return out, fmt.Errorf("read bound PV failed")
	}
	if !binding(pv, pvc) {
		return out, fmt.Errorf("PV claim identity does not match current PVC")
	}
	pods := &core.PodList{}
	if err := p.Reader.List(ctx, pods, client.InNamespace(pvc.Namespace)); err != nil {
		return out, fmt.Errorf("list PVC namespace Pods failed")
	}
	var keys []string
	var maxCap int64
	var latest time.Time
	for _, pod := range pods.Items {
		mounts := mounts(&pod, pvc)
		if len(mounts) == 0 {
			continue
		}
		// PVC references in the kubelet API have no UID. A Pod that may predate a
		// replacement claim cannot prove its mount identity, even with fresh stats.
		if pod.UID == "" || !pod.CreationTimestamp.After(pvc.CreationTimestamp.Time) {
			return out, fmt.Errorf("mount identity ambiguous: recreate consumer Pod after PVC creation")
		}
		// Delayed provisioning creates the PV after Pod creation, but before the
		// Pod starts. Never attribute an older running mount to a replacement PV.
		if pod.Status.StartTime == nil || !pod.Status.StartTime.After(pv.CreationTimestamp.Time) {
			return out, fmt.Errorf("mount identity ambiguous: consumer must start after bound PV creation")
		}
		node := &core.Node{}
		if pod.Spec.NodeName == "" || p.Reader.Get(ctx, client.ObjectKey{Name: pod.Spec.NodeName}, node) != nil || node.UID == "" {
			return out, fmt.Errorf("read consumer node identity failed")
		}
		s, err := p.summary(ctx, node)
		if err != nil {
			return out, err
		}
		for _, mount := range mounts {
			count := 0
			var src Source
			for _, sp := range s.Pods {
				if sp.Ref.Namespace != pod.Namespace || sp.Ref.Name != pod.Name || sp.Ref.UID != string(pod.UID) {
					continue
				}
				for _, v := range sp.Volumes {
					if v.Name != mount {
						continue
					}
					count++
					if v.PVC == nil || v.PVC.Namespace != pvc.Namespace || v.PVC.Name != pvc.Name || v.Time.IsZero() || v.Time.Before(&pod.CreationTimestamp) || v.Time.Before(&pvc.CreationTimestamp) {
						return out, fmt.Errorf("missing, stale or mismatched native volume statistics")
					}
					if v.Capacity == nil || v.Available == nil || *v.Capacity == 0 || *v.Capacity > math.MaxInt64 || *v.Available > *v.Capacity {
						return out, fmt.Errorf("invalid native filesystem byte statistics")
					}
					src = Source{Capacity: int64(*v.Capacity), Available: int64(*v.Available), At: v.Time.Time}
					if inodes {
						if v.Inodes == nil || v.Free == nil || *v.Inodes == 0 || *v.Inodes > math.MaxInt64 || *v.Free > *v.Inodes {
							return out, fmt.Errorf("invalid native inode statistics")
						}
						src.Inodes = int64(*v.Inodes)
						src.Free = int64(*v.Free)
					}
				}
			}
			if count != 1 {
				return out, fmt.Errorf("missing or duplicate native mount statistics")
			}
			out.Sources = append(out.Sources, src)
			keys = append(keys, fmt.Sprintf("kubelet/%s/%s/%s/%s/%s", pvc.UID, pv.UID, node.UID, pod.UID, mount))
			if out.Capacity == 0 || src.Capacity < out.Capacity {
				out.Capacity = src.Capacity
			}
			maxCap = max(maxCap, src.Capacity)
			if out.At.IsZero() || src.At.Before(out.At) {
				out.At = src.At
			}
			if src.At.After(latest) {
				latest = src.At
			}
		}

	}
	if len(out.Sources) == 0 {
		return out, fmt.Errorf("no running Pod with an unambiguous current PVC mount")
	}
	current := &core.PodList{}
	if p.Reader.List(ctx, current, client.InNamespace(pvc.Namespace)) != nil || mountSet(current, pvc) != mountSet(pods, pvc) {
		return Volume{}, fmt.Errorf("consumer mount set changed during collection")
	}

	fresh := &core.PersistentVolumeClaim{}
	freshPV := &core.PersistentVolume{}
	if p.Reader.Get(ctx, client.ObjectKeyFromObject(pvc), fresh) != nil || fresh.UID != pvc.UID || fresh.Spec.VolumeName != pvc.Spec.VolumeName || !fresh.DeletionTimestamp.IsZero() || p.Reader.Get(ctx, client.ObjectKeyFromObject(pv), freshPV) != nil || freshPV.UID != pv.UID || !binding(freshPV, fresh) {
		return Volume{}, fmt.Errorf("PVC or PV identity changed during collection")
	}
	now := time.Now()
	for _, src := range out.Sources {
		if now.Sub(src.At) > p.MaxAge || src.At.After(now.Add(5*time.Second)) {
			return Volume{}, fmt.Errorf("stale or future native measurement at collection completion")
		}
	}
	if maxCap-out.Capacity > maxCap/100 || latest.Sub(out.At) > p.MaxSkew {
		return Volume{}, fmt.Errorf("inconsistent native mount statistics")
	}
	sort.Strings(keys)
	out.SourceID = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(keys, "\n"))))
	return out, nil
}
