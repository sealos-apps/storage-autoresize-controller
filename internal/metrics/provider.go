package metrics

import (
	"context"
	"errors"
	"fmt"
	"github.com/sealos-apps/storage-autoresize-controller/internal/observability"
	core "k8s.io/api/core/v1"
	"sync"
	"time"
)

var ErrIdentityUncertain = errors.New("historical metrics predate current PVC")

// Provider shares one batch snapshot across PVC reconciles. Expired/error data is never reused.
type Provider struct {
	Client     *Client
	TTL        time.Duration
	mu         sync.Mutex
	snapshot   Snapshot
	at         time.Time
	identities map[string]bool
}

func (p *Provider) Volume(ctx context.Context, pvc *core.PersistentVolumeClaim, inodes bool) (Volume, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.identities == nil {
		p.identities = map[string]bool{}
	}
	uid := string(pvc.UID)
	if uid == "" {
		return Volume{}, fmt.Errorf("missing PVC identity")
	}
	if pvc.Annotations["resize.sealos.io/metrics-identity"] != uid {
		safe, known := p.identities[uid]
		if !known {
			var e error
			safe, e = p.Client.IdentitySafe(ctx, pvc.Namespace, pvc.Name, pvc.CreationTimestamp.Time)
			if e != nil {
				return Volume{}, e
			}
			if len(p.identities) >= 10000 {
				p.identities = map[string]bool{}
			}
			p.identities[uid] = safe
		}
		if !safe {
			return Volume{}, ErrIdentityUncertain
		}
	}
	if time.Since(p.at) >= p.TTL || p.at.IsZero() {
		end := observability.Operation(ctx, "metrics_query")
		s, e := p.Client.Snapshot(ctx)
		end(e)
		if e != nil {
			return Volume{}, e
		}
		p.snapshot = s
		p.at = time.Now()
	}
	s := p.snapshot
	s.now = time.Now()
	return s.Volume(pvc.Namespace, pvc.Name, inodes, pvc.CreationTimestamp.Time)
}
