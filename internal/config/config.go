// Package config validates standalone runtime configuration and mounted credentials.
package config

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"github.com/prometheus/common/model"
	"github.com/sealos-apps/storage-autoresize-controller/internal/policy"
	"io"
	"k8s.io/apimachinery/pkg/util/validation"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

type Config struct {
	MetricsSource    string   `json:"metricsSource,omitempty"`
	KubeletCAFile    string   `json:"kubeletCAFile,omitempty"`
	SingleCluster    bool     `json:"singleCluster"`
	MetricsURL       string   `json:"metricsURL"`
	MetricsSelector  string   `json:"metricsSelector"`
	MetricsCAFile    string   `json:"metricsCAFile,omitempty"`
	MetricsTokenFile string   `json:"metricsTokenFile,omitempty"`
	Interval         string   `json:"interval"`
	MaxMetricAge     string   `json:"maxMetricAge"`
	MaxSampleSkew    string   `json:"maxSampleSkew"`
	HTTPTimeout      string   `json:"httpTimeout"`
	IdentityWindow   string   `json:"identityWindow"`
	MaxVolumeSize    string   `json:"maxVolumeSize,omitempty"`
	Namespaces       []string `json:"namespaces"`
	LeaderNamespace  string   `json:"leaderNamespace"`
	LeaderID         string   `json:"leaderID"`
}

func Default() Config {
	return Config{Interval: "1m", MaxMetricAge: "2m", MaxSampleSkew: "30s", HTTPTimeout: "5s", IdentityWindow: "5m", LeaderNamespace: "storage-autoresize-system", LeaderID: "storage-autoresize-controller"}
}

// Selector is deliberately limited to nonempty equality matchers; shared multi-cluster endpoints require a cluster matcher.
var matcher = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*="[^"\\\n]+"(,[a-zA-Z_][a-zA-Z0-9_]*="[^"\\\n]+")*$`)

func Load(path string) (Config, error) {
	c := Default()
	f, e := os.Open(path)
	if e != nil {
		return c, fmt.Errorf("open controller configuration: %w", e)
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	if e = d.Decode(&c); e != nil {
		return c, fmt.Errorf("invalid controller configuration")
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return c, fmt.Errorf("trailing controller configuration")
	}
	return c, c.Validate()
}

// Source preserves URL-based existing installations; fresh installs use native statistics.
func (c Config) Source() string {
	if c.MetricsSource != "" {
		return c.MetricsSource
	}
	if c.MetricsURL != "" {
		return "prometheus"
	}
	return "kubelet"
}
func (c Config) Validate() error {
	switch c.Source() {
	case "kubelet":
		if c.MetricsURL != "" || c.MetricsSelector != "" || c.MetricsCAFile != "" || c.MetricsTokenFile != "" || c.SingleCluster {
			return fmt.Errorf("kubelet source cannot use Prometheus configuration")
		}
	case "prometheus":
		if c.KubeletCAFile != "" {
			return fmt.Errorf("prometheus source cannot use kubeletCAFile")
		}

		u, e := url.Parse(c.MetricsURL)
		if e != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("metricsURL must be an HTTP(S) endpoint without credentials, query or fragment")
		}
		if !matcher.MatchString(c.MetricsSelector) {
			return fmt.Errorf("metricsSelector requires nonempty equality label matchers")
		}
		if c.MetricsTokenFile != "" && u.Scheme != "https" {
			return fmt.Errorf("bearer authentication requires HTTPS")
		}
		seen := map[string]bool{}
		for _, part := range strings.Split(c.MetricsSelector, ",") {
			key := strings.SplitN(part, "=", 2)[0]
			if !model.LabelName(key).IsValid() || key == "__name__" || key == "namespace" || key == "persistentvolumeclaim" || seen[key] {
				return fmt.Errorf("invalid or repeated source selector label")
			}
			seen[key] = true
		}
		if !c.SingleCluster && !seen["cluster"] && !seen["cluster_id"] && !seen["kubernetes_cluster"] {
			return fmt.Errorf("declare singleCluster or provide a cluster identity equality matcher")
		}
	default:
		return fmt.Errorf("metricsSource must be kubelet or prometheus")
	}

	for _, s := range []string{c.Interval, c.MaxMetricAge, c.MaxSampleSkew, c.HTTPTimeout, c.IdentityWindow} {
		d, e := time.ParseDuration(s)
		if e != nil || d <= 0 {
			return fmt.Errorf("durations must be positive")
		}
	}
	if len(validation.IsDNS1123Subdomain(c.LeaderID)) > 0 || len(validation.IsDNS1123Label(c.LeaderNamespace)) > 0 {
		return fmt.Errorf("invalid leader identity")
	}
	ns := map[string]bool{}
	for _, n := range c.Namespaces {
		if len(validation.IsDNS1123Label(n)) > 0 || ns[n] {
			return fmt.Errorf("invalid or duplicate namespace")
		}
		ns[n] = true
	}
	if c.MaxVolumeSize != "" {
		if _, e := policy.Bytes(c.MaxVolumeSize); e != nil {
			return fmt.Errorf("invalid maxVolumeSize")
		}
	}
	return nil
}
func Duration(s string) time.Duration { d, _ := time.ParseDuration(s); return d }

type tokenTransport struct {
	base http.RoundTripper
	path string
}

func (t tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	b, e := os.ReadFile(t.path)
	if e != nil {
		return nil, fmt.Errorf("read mounted metrics credential")
	}
	token := strings.TrimSpace(string(b))
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, fmt.Errorf("invalid mounted metrics credential")
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	return t.base.RoundTrip(r)
}
func (c Config) HTTPClient() (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if c.MetricsCAFile != "" {
		b, e := os.ReadFile(c.MetricsCAFile)
		if e != nil {
			return nil, fmt.Errorf("read metrics CA")
		}
		pool, e := x509.SystemCertPool()
		if e != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(b) {
			return nil, fmt.Errorf("invalid metrics CA")
		}
		transport.TLSClientConfig.RootCAs = pool
	}
	var rt http.RoundTripper = transport
	if c.MetricsTokenFile != "" {
		rt = tokenTransport{base: rt, path: c.MetricsTokenFile}
	}
	return &http.Client{Transport: rt, Timeout: Duration(c.HTTPTimeout), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
