package metrics

import (
	"context"
	"github.com/sealos-apps/storage-autoresize-controller/internal/observability"
	core "k8s.io/api/core/v1"
	"sync"
	"time"
)

// Provider shares one batch snapshot across PVC reconciles. Expired/error data is never reused.
type Provider struct {
	Client   *Client
	TTL      time.Duration
	mu       sync.Mutex
	snapshot Snapshot
	at       time.Time
}

func (p *Provider) Volume(ctx context.Context, pvc *core.PersistentVolumeClaim, inodes bool) (Volume, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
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
