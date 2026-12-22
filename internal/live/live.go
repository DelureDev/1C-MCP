package live

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
	"onec-mcp/internal/profile"
)

type Secret struct {
	Login    string
	Password string
}
type Store interface {
	Read(string) (Secret, error)
	Write(string, Secret) error
}
type Reader struct {
	Profile       profile.Profile
	Store         Store
	Transport     http.RoundTripper
	AllowAnalysis bool
	AllowQueries  bool
	AllowWrites   bool
	active        sync.Map // one query per instance in this MCP process
}

func (r *Reader) QueriesEnabled() bool  { return r.AllowQueries || r.AllowAnalysis }
func (r *Reader) AnalysisEnabled() bool { return r.AllowAnalysis }

func (r *Reader) granted(i domain.Info) bool {
	return r.QueriesEnabled() && slices.Contains(i.Operations, domain.Validate.Operation) && slices.Contains(i.Operations, domain.Execute.Operation)
}

var discovery = [...]domain.Route{domain.Search, domain.Describe, domain.Relations, domain.Report}

func Transport() *http.Transport {
	dialer := &net.Dialer{}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// HTTP.sys can accept IPv6 TCP and reset TLS on an IPv4-only IIS
			// binding. Keep the original localhost name for SNI and verification.
			return dialer.DialContext(ctx, network, dialAddress(addr))
		},
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 2,
	}
}

func dialAddress(addr string) string {
	if addr == "localhost:8443" {
		return "127.0.0.1:8443"
	}
	return addr
}

func (r *Reader) client(base string) (*onec.Client, profile.LiveBase, *domain.Fault) {
	if profile.ValidateLive(r.Profile) != nil {
		return nil, profile.LiveBase{}, domain.Invalid
	}
	for _, b := range r.Profile.LiveBases {
		if b.ID == base {
			s, e := r.Store.Read(b.Credential)
			if e != nil {
				return nil, b, domain.Auth
			}
			t := r.Transport
			if t == nil {
				t = Transport()
			}
			c, e := onec.New(b.Endpoint, s.Login, s.Password, t)
			if e != nil {
				return nil, b, domain.Transport
			}
			return c, b, nil
		}
	}
	return nil, profile.LiveBase{}, domain.Unavailable
}
func (r *Reader) Info(ctx context.Context, base, id string) (domain.Info, *domain.Fault) {
	c, b, f := r.client(base)
	if f != nil {
		return domain.Info{}, f
	}
	i, f := c.Info(ctx, id)
	if f != nil {
		return i, f
	}
	if i.Instance != b.Instance || i.User != b.User {
		return domain.Info{}, domain.Changed
	}
	ops := []string{}
	for _, route := range discovery {
		if slices.Contains(i.Operations, route.Operation) {
			ops = append(ops, route.Operation)
		}
	}
	if r.granted(i) {
		ops = append(ops, domain.Validate.Operation, domain.Execute.Operation)
	} else {
		i.References = []string{}
	}
	if r.AllowAnalysis && domain.SupportsAnalysis(i, false) {
		ops = append(ops, domain.Snapshot.Operation)
		if domain.SupportsAnalysis(i, true) {
			ops = append(ops, domain.RunReport.Operation)
		}
	} else {
		i.Limits.SnapshotRows, i.Limits.SnapshotBytes, i.Limits.SnapshotTimeout = 0, 0, 0
		i.SnapshotEngine = ""
	}
	if r.AllowWrites && slices.Contains(i.Operations, "write") {
		ops = append(ops, "write")
	}
	i.Operations = ops
	return i, nil
}
func (r *Reader) Read(ctx context.Context, base, id string, i domain.Info, route domain.Route, body map[string]any) (data map[string]any, fault *domain.Fault) {
	analysis := domain.AnalysisRoute(route)
	if analysis && (!r.AllowAnalysis || !domain.SupportsAnalysis(i, route == domain.RunReport || route == domain.ReportOptions)) {
		return nil, domain.Denied
	}
	if route == domain.Validate || route == domain.Execute || route == domain.Totals || route == domain.Snapshot || route == domain.RunReport {
		if !r.granted(i) || (route == domain.Totals && !domain.TotalsSupported(i.CFE)) {
			return nil, domain.Denied
		}
		if _, busy := r.active.LoadOrStore(i.Instance, struct{}{}); busy {
			return nil, domain.Busy
		}
		// A broken connection says nothing about cancellation in 1C. Quarantine
		// this instance for this process. Check the server before restarting.
		defer func() {
			if fault != domain.ExecutionUnknown {
				r.active.Delete(i.Instance)
			}
		}()
	} else if (!analysis && !slices.Contains(discovery[:], route)) || !slices.Contains(i.Operations, route.Operation) {
		return nil, domain.Denied
	}
	c, b, f := r.client(base)
	if f != nil {
		return nil, f
	}
	if i.Instance != b.Instance || i.User != b.User {
		return nil, domain.Changed
	}
	return c.Read(ctx, id, i, route, body)
}
func encodeSecret(s Secret) []byte { b, _ := json.Marshal(s); return b }
