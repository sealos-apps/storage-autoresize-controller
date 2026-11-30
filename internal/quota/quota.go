// Package quota prechecks native storage quota; API admission remains authoritative.
package quota

import (
	"fmt"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"strings"
)

func storageKey(k core.ResourceName) bool {
	return k == core.ResourceRequestsStorage || strings.HasSuffix(string(k), ".storageclass.storage.k8s.io/requests.storage")
}
func Check(quotas []core.ResourceQuota, sc string, delta int64) error {
	if delta <= 0 {
		return fmt.Errorf("invalid expansion delta")
	}
	keys := []core.ResourceName{core.ResourceRequestsStorage, core.ResourceName(sc + ".storageclass.storage.k8s.io/requests.storage")}
	for _, q := range quotas {
		hasStorage := false
		for k := range q.Spec.Hard {
			if storageKey(k) {
				hasStorage = true
			}
		}
		for k := range q.Status.Hard {
			if storageKey(k) {
				hasStorage = true
			}
		}
		if hasStorage && (len(q.Spec.Scopes) > 0 || q.Spec.ScopeSelector != nil) {
			return fmt.Errorf("UnsupportedQuotaScope: %s", q.Name)
		}
		for _, key := range keys {
			hard, specOK := q.Spec.Hard[key]
			status, statusOK := q.Status.Hard[key]
			used, usedOK := q.Status.Used[key]
			if !specOK && !statusOK {
				continue
			}
			if !specOK || !statusOK || !usedOK || hard.Cmp(status) != 0 || used.Sign() < 0 {
				return fmt.Errorf("quota %s storage status not synchronized", q.Name)
			}
			candidate := used.DeepCopy()
			candidate.Add(*resource.NewQuantity(delta, resource.BinarySI))
			if candidate.Cmp(hard) > 0 {
				return fmt.Errorf("quota %s: insufficient %s for full increment", q.Name, key)
			}
		}
	}
	return nil
}
