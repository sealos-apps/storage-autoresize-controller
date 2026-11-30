// Package metrics validates batch kubelet volume measurements from one Prometheus endpoint.
package metrics

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

var Names = []string{"kubelet_volume_stats_capacity_bytes", "kubelet_volume_stats_available_bytes", "kubelet_volume_stats_inodes", "kubelet_volume_stats_inodes_free"}

type Client struct {
	URL, Selector   string
	HTTP            *http.Client
	MaxAge, MaxSkew time.Duration
}
type sample struct {
	labels map[string]string
	value  float64
	at     time.Time
}
type Snapshot struct {
	groups          map[string]map[string]map[string]sample
	now             time.Time
	maxAge, maxSkew time.Duration
}
type Source struct {
	Capacity, Available, Inodes, Free int64
	At                                time.Time
}
type Volume struct {
	Sources  []Source
	SourceID string
	Capacity int64
	At       time.Time
}

func (v Volume) Triggered(f func(int64, int64, int64, int64) bool) bool {
	for _, s := range v.Sources {
		if f(s.Capacity, s.Available, s.Inodes, s.Free) {
			return true
		}
	}
	return false
}
func sourceKey(m map[string]string) string {
	keys := []string{}
	for k := range m {
		if k != "__name__" && k != "namespace" && k != "persistentvolumeclaim" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%q;", k, m[k])
	}
	return b.String()
}
func (c *Client) query(ctx context.Context, q string, at time.Time) ([]sample, error) {
	u, e := url.Parse(c.URL)
	if e != nil {
		return nil, fmt.Errorf("invalid metrics URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/query"
	args := u.Query()
	args.Set("query", q)
	args.Set("time", strconv.FormatInt(at.Unix(), 10))
	u.RawQuery = args.Encode()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return nil, fmt.Errorf("create metrics request")
	}
	h := c.HTTP
	if h == nil {
		h = &http.Client{Timeout: 5 * time.Second}
	}
	resp, e := h.Do(req)
	if e != nil {
		return nil, fmt.Errorf("metrics request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metrics HTTP %d", resp.StatusCode)
	}
	var body struct {
		Status   string   `json:"status"`
		Partial  bool     `json:"isPartial"`
		Warnings []string `json:"warnings"`
		Data     struct {
			Type   string `json:"resultType"`
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  []json.RawMessage `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	if e != nil || len(data) > 16<<20 {
		return nil, fmt.Errorf("metrics response too large or unreadable")
	}
	if e = json.Unmarshal(data, &body); e != nil || body.Status != "success" || body.Partial || len(body.Warnings) > 0 || body.Data.Type != "vector" {
		return nil, fmt.Errorf("invalid or partial metrics response")
	}
	out := make([]sample, 0, len(body.Data.Result))
	for _, r := range body.Data.Result {
		if len(r.Value) != 2 {
			return nil, fmt.Errorf("invalid metric sample")
		}
		var evaluated float64
		if json.Unmarshal(r.Value[0], &evaluated) != nil || math.IsNaN(evaluated) || math.IsInf(evaluated, 0) || evaluated <= 0 || math.Abs(evaluated-float64(at.Unix())) > 2 {
			return nil, fmt.Errorf("invalid evaluation timestamp")
		}
		var value string
		if json.Unmarshal(r.Value[1], &value) != nil {
			return nil, fmt.Errorf("invalid metric value")
		}
		v, e := strconv.ParseFloat(value, 64)
		if e != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("non-finite metric value")
		}
		out = append(out, sample{labels: r.Metric, value: v})
	}
	return out, nil
}
func (c *Client) Snapshot(ctx context.Context) (Snapshot, error) {
	now := time.Now()
	s := Snapshot{groups: map[string]map[string]map[string]sample{}, now: now, maxAge: c.MaxAge, maxSkew: c.MaxSkew}
	selector := strings.TrimSpace(c.Selector)
	suffix := ""
	if selector != "" {
		suffix = "," + selector
	}
	values, e := c.query(ctx, `{__name__=~"kubelet_volume_stats_(capacity_bytes|available_bytes|inodes|inodes_free)"`+suffix+`}`, now)
	if e != nil {
		return s, e
	}
	timestamps := map[string]map[string]time.Time{}
	for _, name := range Names {
		rows, e := c.query(ctx, "timestamp("+name+"{"+selector+"})", now)
		if e != nil {
			return s, e
		}
		timestamps[name] = map[string]time.Time{}
		for _, r := range rows {
			k := r.labels["namespace"] + "/" + r.labels["persistentvolumeclaim"] + "/" + sourceKey(r.labels)
			if _, ok := timestamps[name][k]; ok {
				return s, fmt.Errorf("duplicate timestamp source")
			}
			sec, frac := math.Modf(r.value)
			timestamps[name][k] = time.Unix(int64(sec), int64(frac*1e9))
		}
	}
	for _, v := range values {
		ns, n := v.labels["namespace"], v.labels["persistentvolumeclaim"]
		name := v.labels["__name__"]
		if ns == "" || n == "" || v.labels["instance"] == "" {
			return s, fmt.Errorf("missing metric identity labels")
		}
		st, ok := timestamps[name]
		if !ok {
			continue
		}
		key := sourceKey(v.labels)
		v.at = st[ns+"/"+n+"/"+key]
		pvc := ns + "/" + n
		if s.groups[pvc] == nil {
			s.groups[pvc] = map[string]map[string]sample{}
		}
		if s.groups[pvc][key] == nil {
			s.groups[pvc][key] = map[string]sample{}
		}
		if _, ok := s.groups[pvc][key][name]; ok {
			return s, fmt.Errorf("duplicate metric source")
		}
		s.groups[pvc][key][name] = v
	}
	return s, nil
}
func (s Snapshot) Volume(ns, name string, inodes bool, created time.Time) (Volume, error) {
	var v Volume
	groups := s.groups[ns+"/"+name]
	if len(groups) == 0 {
		return v, fmt.Errorf("no volume metrics")
	}
	keys := []string{}
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var minCap, maxCap int64
	for _, key := range keys {
		g := groups[key]
		need := Names[:2]
		if inodes {
			need = Names
		}
		earliest, latest := s.now.Add(time.Hour), time.Time{}
		nums := map[string]int64{}
		for _, n := range need {
			r, ok := g[n]
			if !ok || r.at.IsZero() || r.at.Before(created) || s.now.Sub(r.at) > s.maxAge || r.at.After(s.now.Add(5*time.Second)) || r.value < 0 || r.value >= float64(math.MaxInt64) || math.Trunc(r.value) != r.value {
				return v, fmt.Errorf("missing, stale or invalid metrics")
			}
			if r.at.Before(earliest) {
				earliest = r.at
			}
			if r.at.After(latest) {
				latest = r.at
			}
			nums[n] = int64(r.value)
		}
		if latest.Sub(earliest) > s.maxSkew {
			return v, fmt.Errorf("metric sample skew")
		}
		src := Source{Capacity: nums[Names[0]], Available: nums[Names[1]], Inodes: nums[Names[2]], Free: nums[Names[3]], At: earliest}
		if src.Capacity <= 0 || src.Available > src.Capacity || inodes && (src.Inodes <= 0 || src.Free > src.Inodes) {
			return v, fmt.Errorf("invalid metric ranges")
		}
		v.Sources = append(v.Sources, src)
		if minCap == 0 || src.Capacity < minCap {
			minCap = src.Capacity
		}
		maxCap = max(maxCap, src.Capacity)
		if v.At.IsZero() || earliest.Before(v.At) {
			v.At = earliest
		}
	}
	if maxCap-minCap > maxCap/100 {
		return v, fmt.Errorf("conflicting source capacities")
	}
	v.Capacity = minCap
	v.SourceID = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(keys, "\n"))))
	return v, nil
}

// Fits permits up to 10% filesystem overhead and 16MiB of reporting alignment.
func Fits(filesystem, request int64) bool {
	return filesystem > 0 && request > 0 && filesystem >= request-request/10 && filesystem <= request+min(request/10, 16<<20)
}

// Expanded requires post-request samples, near-target capacity and >=80% of requested growth.
func Expanded(v Volume, before, target, priorCapacity int64, requested time.Time) bool {
	if target <= priorCapacity || !v.At.After(requested) || !Fits(v.Capacity, target) {
		return false
	}
	delta := target - priorCapacity
	return v.Capacity > before && v.Capacity-before >= delta-delta/5
}

// IdentitySafe checks for continuously exported pre-creation series. Any such
// series is evidence of name reuse and requires an operator UID acknowledgement.
func (c *Client) IdentitySafe(ctx context.Context, ns, name string, created time.Time) (bool, error) {
	if created.IsZero() {
		return false, fmt.Errorf("missing PVC creation time")
	}
	selector := c.Selector + ",namespace=" + strconv.Quote(ns) + ",persistentvolumeclaim=" + strconv.Quote(name)
	rows, e := c.query(ctx, "count_over_time(kubelet_volume_stats_capacity_bytes{"+selector+"}[24h])", created.Add(-time.Second))
	if e != nil {
		return false, e
	}
	return len(rows) == 0, nil
}
