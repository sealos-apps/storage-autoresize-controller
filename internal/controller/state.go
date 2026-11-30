package controller

import (
	"encoding/json"
	"github.com/sealos-apps/storage-autoresize-controller/internal/policy"
	core "k8s.io/api/core/v1"
	"strings"
	"time"
)

const RecordKey = policy.Prefix + "state"
const ReasonKey = policy.Prefix + "status"
const MessageKey = policy.Prefix + "message"

type State struct {
	Version      int       `json:"version"`
	UID          string    `json:"uid"`
	Target       int64     `json:"target"`
	NativeBefore int64     `json:"nativeBefore,omitempty"`
	Prior        int64     `json:"prior"`
	Before       int64     `json:"before"`
	Source       string    `json:"source"`
	RequestedAt  time.Time `json:"requestedAt,omitempty"`
	CompletedAt  time.Time `json:"completedAt,omitempty"`
}

func load(p *core.PersistentVolumeClaim) (State, bool) {
	var s State
	raw := p.Annotations[RecordKey]
	if len(raw) > 2048 || json.Unmarshal([]byte(raw), &s) != nil {
		return s, false
	}
	valid := s.Version == 1 && s.UID == string(p.UID) && s.Target == p.Spec.Resources.Requests.Storage().Value() && s.Target > 0 && s.Before > 0 && len(s.Source) == 64 && (!s.RequestedAt.IsZero() || !s.CompletedAt.IsZero())
	if s.CompletedAt.IsZero() && !s.RequestedAt.IsZero() && (s.NativeBefore < s.Prior || s.NativeBefore >= s.Target) {
		valid = false
	}
	if !s.RequestedAt.IsZero() && (s.Prior <= 0 || s.Prior >= s.Target) {
		valid = false
	}
	return s, valid
}
func nativeBusy(p *core.PersistentVolumeClaim) bool {
	if p.Spec.Resources.Requests.Storage().Cmp(*p.Status.Capacity.Storage()) > 0 {
		return true
	}
	for _, c := range p.Status.Conditions {
		if strings.Contains(string(c.Type), "Resize") && c.Status != core.ConditionFalse {
			return true
		}
	}
	if q, ok := p.Status.AllocatedResources[core.ResourceStorage]; ok && q.Cmp(*p.Spec.Resources.Requests.Storage()) != 0 {
		return true
	}
	for _, s := range p.Status.AllocatedResourceStatuses {
		if s != "" {
			return true
		}
	}
	return false
}
