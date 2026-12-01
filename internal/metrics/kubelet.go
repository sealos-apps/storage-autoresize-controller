package metrics

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/sealos-apps/storage-autoresize-controller/internal/observability"
	core "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
)

type kubeletHTTP struct{ dns, ip *http.Client }

// KubeletClient authenticates with Kubernetes credentials but independently
// verifies kubelet serving certificates. It never uses the node proxy API.
type KubeletClient struct {
	config  *rest.Config
	mu      sync.Mutex
	clients map[string]kubeletHTTP
}

func NewKubeletClient(config *rest.Config, caFile string, timeout time.Duration) (*KubeletClient, error) {
	c := rest.CopyConfig(config)
	// Do not inherit an insecure development kubeconfig into node requests.
	c.Insecure = false
	c.ServerName = ""
	c.NextProtos = nil
	c.Timeout = timeout
	c.Transport = nil
	c.Proxy = nil
	if caFile != "" {
		data, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read kubelet CA bundle failed")
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("invalid kubelet CA bundle")
		}
		c.CAFile = ""
		c.CAData = data
	}
	return &KubeletClient{config: c, clients: map[string]kubeletHTTP{}}, nil
}
func (c *KubeletClient) Summary(ctx context.Context, node *core.Node) (data []byte, err error) {
	finish := observability.Operation(ctx, "kubelet_summary")
	defer func() { finish(err) }()
	address := ""
	for _, a := range node.Status.Addresses {
		if a.Type == core.NodeInternalIP && net.ParseIP(a.Address) != nil {
			address = a.Address
			break
		}
	}
	port := node.Status.DaemonEndpoints.KubeletEndpoint.Port
	if address == "" || port <= 0 || port > 65535 || node.Name == "" {
		return nil, fmt.Errorf("node has no valid internal kubelet endpoint")
	}
	endpoint := "https://" + net.JoinHostPort(address, strconv.Itoa(int(port)))
	key := string(node.UID) + "/" + node.Name + "/" + endpoint
	c.mu.Lock()
	h, ok := c.clients[key]
	if !ok {
		cfg := rest.CopyConfig(c.config)
		cfg.Host = endpoint
		cfg.ServerName = node.Name
		dns, err := rest.HTTPClientFor(cfg)
		if err != nil {
			c.mu.Unlock()
			return nil, fmt.Errorf("configure kubelet TLS transport failed")
		}
		cfg.ServerName = address
		ip, err := rest.HTTPClientFor(cfg)
		if err != nil {
			c.mu.Unlock()
			return nil, fmt.Errorf("configure kubelet TLS transport failed")
		}
		dns.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		ip.CheckRedirect = dns.CheckRedirect
		h = kubeletHTTP{dns: dns, ip: ip}
		if len(c.clients) >= 10000 {
			for _, old := range c.clients {
				old.dns.CloseIdleConnections()
				old.ip.CloseIdleConnections()
			}
			c.clients = map[string]kubeletHTTP{}
		}
		c.clients[key] = h
	}
	c.mu.Unlock()
	request := func(h *http.Client) (*http.Response, error) {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/stats/summary", nil)
		if err != nil {
			return nil, err
		}
		return h.Do(r)
	}
	response, err := request(h.dns)
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		response, err = request(h.ip)
	}
	if err != nil {
		return nil, fmt.Errorf("kubelet HTTPS request failed; verify serving CA, node SAN, connectivity and authentication")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kubelet statistics HTTP %d", response.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(response.Body, (16<<20)+1))
	if err != nil || len(data) > 16<<20 {
		return nil, fmt.Errorf("kubelet statistics body too large or unreadable")
	}
	return data, nil
}
