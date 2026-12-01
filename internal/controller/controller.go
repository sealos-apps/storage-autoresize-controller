package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	core "k8s.io/api/core/v1"
	storage "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/sealos-apps/storage-autoresize-controller/internal/metrics"
	"github.com/sealos-apps/storage-autoresize-controller/internal/observability"
	"github.com/sealos-apps/storage-autoresize-controller/internal/policy"
	"github.com/sealos-apps/storage-autoresize-controller/internal/quota"
)

type VolumeReader interface {
	Volume(context.Context, *core.PersistentVolumeClaim, bool) (metrics.Volume, error)
}
type Reconciler struct {
	Client                   client.Client
	Reader                   client.Reader
	Volumes                  VolumeReader
	Events                   record.EventRecorder
	Interval, IdentityWindow time.Duration
	MaxBytes                 int64
	Namespaces               []string
	Now                      func() time.Time
}

func (r *Reconciler) inScope(ns string) bool {
	if len(r.Namespaces) == 0 {
		return true
	}
	for _, n := range r.Namespaces {
		if n == ns {
			return true
		}
	}
	return false
}
func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}
func (r *Reconciler) write(ctx context.Context, p *core.PersistentVolumeClaim, reason, message string, state *State, target int64) error {
	old := p.DeepCopy()
	previous := p.Annotations[ReasonKey]
	if p.Annotations == nil {
		p.Annotations = map[string]string{}
	}
	p.Annotations[ReasonKey] = reason
	p.Annotations[MessageKey] = message
	if state != nil {
		raw, e := json.Marshal(state)
		if e != nil {
			return e
		}
		p.Annotations[RecordKey] = string(raw)
	}
	if target > 0 {
		p.Spec.Resources.Requests[core.ResourceStorage] = *resource.NewQuantity(target, resource.BinarySI)
	}
	if previous == reason && old.Annotations[MessageKey] == message && old.Annotations[RecordKey] == p.Annotations[RecordKey] && target == 0 {
		return nil
	}
	end := observability.Operation(ctx, "pvc_patch")
	e := r.Client.Patch(ctx, p, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{}))
	end(e)
	if e != nil {
		return fmt.Errorf("patch PVC decision: %w", e)
	}
	if previous != reason {
		observability.Decision(ctx, p.Namespace, p.Name, reason)
		if r.Events != nil {
			kind := core.EventTypeNormal
			if reason == "Error" || reason == "QuotaBlocked" || reason == "InvalidPolicy" {
				kind = core.EventTypeWarning
			}
			r.Events.Event(p, kind, reason, message)
		}
	}
	return nil
}
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, err error) {
	finish := observability.Operation(ctx, "reconcile")
	defer func() {
		finish(err)
		if err != nil {
			result = ctrl.Result{}
		}
	}()
	result.RequeueAfter = r.Interval
	if !r.inScope(req.Namespace) {
		return ctrl.Result{}, nil
	}
	raw := &unstructured.Unstructured{}
	raw.SetAPIVersion("v1")
	raw.SetKind("PersistentVolumeClaim")
	p := &core.PersistentVolumeClaim{}
	if e := r.Reader.Get(ctx, req.NamespacedName, raw); e != nil {
		if apierrors.IsNotFound(e) {
			return ctrl.Result{}, nil
		}
		return result, e
	}
	if e := runtime.DefaultUnstructuredConverter.FromUnstructured(raw.Object, p); e != nil {
		return result, fmt.Errorf("decode PVC: %w", e)
	}
	if !p.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	// A missing limit is the explicit opt-out; retain history for inspection.
	if _, ok := p.Annotations[policy.Prefix+"storage_limit"]; !ok {
		return ctrl.Result{}, nil
	}
	report := func(reason, message string, s *State, target int64) (ctrl.Result, error) {
		return result, r.write(ctx, p, reason, message, s, target)
	}
	if p.Spec.StorageClassName == nil || *p.Spec.StorageClassName == "" {
		return report("Unsupported", "a StorageClass is required", nil, 0)
	}
	sc := &storage.StorageClass{}
	if e := r.Reader.Get(ctx, client.ObjectKey{Name: *p.Spec.StorageClassName}, sc); e != nil {
		return result, fmt.Errorf("read StorageClass: %w", e)
	}
	if sc.Annotations[policy.Prefix+"enabled"] != "true" {
		return ctrl.Result{}, nil
	}
	if sc.AllowVolumeExpansion == nil || !*sc.AllowVolumeExpansion || p.Spec.VolumeMode != nil && *p.Spec.VolumeMode != core.PersistentVolumeFilesystem || p.Status.Phase != core.ClaimBound {
		return report("Unsupported", "requires a Bound filesystem PVC and expandable StorageClass", nil, 0)
	}
	pol, e := policy.Parse(p.Annotations, r.MaxBytes)
	if e != nil {
		return report("InvalidPolicy", e.Error(), nil, 0)
	}
	request, capacity := p.Spec.Resources.Requests.Storage().Value(), p.Status.Capacity.Storage().Value()
	if request <= 0 || capacity <= 0 {
		return report("Unsupported", "missing native storage capacity", nil, 0)
	}
	legacy, _, _ := unstructured.NestedString(raw.Object, "status", "resizeStatus")
	if nativeBusy(p) || legacy != "" {
		return report("Resizing", "waiting for native expansion or allocated-resource recovery", nil, 0)
	}
	volume, e := r.Volumes.Volume(ctx, p, pol.Inodes > 0)
	if e != nil {
		if errors.Is(e, metrics.ErrIdentityUncertain) {
			return report("WaitingForMetrics", "historical metrics predate this PVC; verify volume identity before acknowledging its current UID", nil, 0)
		}
		return report("WaitingForMetrics", "waiting for complete, fresh, consistent volume statistics", nil, 0)
	}
	if !metrics.Fits(volume.Capacity, max(request, capacity)) {
		return report("WaitingForMetrics", "filesystem statistics do not match native capacity", nil, 0)
	}
	now := r.now()
	if now.Before(p.CreationTimestamp.Add(r.IdentityWindow)) {
		return report("WaitingForMetrics", "new PVC identity observation window", nil, 0)
	}
	state, valid := load(p)
	if !valid {
		state = State{Version: 1, UID: string(p.UID), Target: request, Before: volume.Capacity, Source: volume.SourceID, CompletedAt: now}
		return report("Cooldown", "baseline established; waiting for cooldown", &state, 0)
	}
	if state.CompletedAt.After(now) || state.RequestedAt.After(now) {
		return report("Error", "operation record has a future timestamp", nil, 0)
	}
	if state.CompletedAt.IsZero() {
		if !metrics.Expanded(volume, state.Before, capacity, state.NativeBefore, state.RequestedAt) {
			return report("Resizing", "native capacity is ready; waiting for post-request filesystem growth", nil, 0)
		}
		state.CompletedAt = now
		state.Source = volume.SourceID
		return report("Cooldown", "filesystem expansion confirmed; waiting for cooldown", &state, 0)
	}
	// A source change never discards a known unfinished operation. Only after
	// confirming its growth (above) may a source establish a new baseline.
	if state.Source != volume.SourceID {
		state = State{Version: 1, UID: string(p.UID), Target: request, Before: volume.Capacity, Source: volume.SourceID, CompletedAt: now}
		return report("Cooldown", "source baseline changed; waiting for cooldown", &state, 0)
	}
	if now.Sub(state.CompletedAt) < pol.Cooldown {
		return report("Cooldown", "waiting for cooldown", nil, 0)
	}
	target, e := pol.Target(request, capacity)
	if e != nil {
		return report("InvalidPolicy", e.Error(), nil, 0)
	}
	if target <= max(request, capacity) {
		return report("LimitReached", "PVC storage limit reached", nil, 0)
	}
	if !volume.Triggered(pol.Triggered) {
		return report("Ready", "thresholds have not been crossed", nil, 0)
	}
	// Re-read immediately before quota calculation. Never replay a target after changes.
	latest := &core.PersistentVolumeClaim{}
	if e := r.Reader.Get(ctx, req.NamespacedName, latest); e != nil {
		return result, e
	}
	if latest.ResourceVersion != p.ResourceVersion {
		return result, nil
	}
	quotas := &core.ResourceQuotaList{}
	end := observability.Operation(ctx, "quota_read")
	e = r.Reader.List(ctx, quotas, client.InNamespace(p.Namespace))
	end(e)
	if e != nil {
		return result, fmt.Errorf("read namespace quota: %w", e)
	}
	if e = quota.Check(quotas.Items, *p.Spec.StorageClassName, target-request); e != nil {
		return report("QuotaBlocked", e.Error(), nil, 0)
	}
	state = State{Version: 1, UID: string(p.UID), Target: target, Prior: request, NativeBefore: capacity, Before: volume.Capacity, Source: volume.SourceID, RequestedAt: now}
	e = r.write(ctx, p, "Resizing", "expansion request submitted; waiting for CSI and filesystem", &state, target)
	// Admission races and response loss are retried only after a fresh read next reconcile.
	if e != nil {
		if apierrors.IsForbidden(e) && strings.Contains(strings.ToLower(e.Error()), "exceeded quota") {
			fresh := &core.PersistentVolumeClaim{}
			if readErr := r.Reader.Get(ctx, req.NamespacedName, fresh); readErr == nil {
				p = fresh
				_ = r.write(ctx, p, "QuotaBlocked", "quota admission rejected the expansion; waiting for a fresh evaluation", nil, 0)
			}
			return ctrl.Result{}, e
		}
		return result, e
	}
	return result, nil
}
func (r *Reconciler) SetupWithManager(m ctrl.Manager) error {
	mapPVC := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		list := &core.PersistentVolumeClaimList{}
		opts := []client.ListOption{}
		if o.GetNamespace() != "" {
			opts = append(opts, client.InNamespace(o.GetNamespace()))
		}
		if r.Client.List(ctx, list, opts...) != nil {
			return nil
		}
		out := make([]reconcile.Request, 0, len(list.Items))
		for _, p := range list.Items {
			if r.inScope(p.Namespace) {
				out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&p)})
			}
		}
		return out
	})
	return ctrl.NewControllerManagedBy(m).For(&core.PersistentVolumeClaim{}).Watches(&storage.StorageClass{}, mapPVC).Watches(&core.ResourceQuota{}, mapPVC).Complete(r)
}
