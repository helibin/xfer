package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/qiniu-kit/xfer/apps/relay/internal/domain"
	"github.com/qiniu/go-sdk/v7/client"
)

type connectionTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t connectionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	u := *r.URL
	u.Scheme, u.Host = t.target.Scheme, t.target.Host
	r.URL = &u
	return t.base.RoundTrip(r)
}

func TestConnectionUnconfiguredAndJSONContract(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XFER_HOME", home)
	for _, args := range [][]string{{"test"}, {"test", "--json"}, {"test", "unexpected", "--json"}} {
		var out, stderr bytes.Buffer
		if code := Run(context.Background(), args, &out, &stderr); code != 2 {
			t.Fatalf("%v: code=%d out=%q err=%q", args, code, out.String(), stderr.String())
		}
		if strings.Contains(strings.Join(args, " "), "--json") {
			var v result
			if json.Unmarshal(out.Bytes(), &v) != nil || v.SchemaVersion != 1 || v.Status != "failed" || v.ErrorCode != domain.InvalidConfig || stderr.Len() != 0 {
				t.Fatalf("invalid JSON contract: %q %q", out.String(), stderr.String())
			}
		} else if !strings.Contains(stderr.String(), "xfer init") {
			t.Fatalf("missing next step: %q", stderr.String())
		}
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 0 {
		t.Fatal("unconfigured connection check created local data")
	}
}

func TestConnectionQiniuReadOnlyHTTP(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XFER_HOME", home)
	workflow := workflowConfig{Provider: "qiniu", AccessKey: "connection-test-ak", SecretKey: "connection-test-sk", Bucket: "connection-test", Prefix: "demo"}
	if err := writeWorkflowConfig(filepath.Join(home, "workflow.json"), workflow); err != nil {
		t.Fatal(err)
	}
	var status atomic.Int32
	status.Store(200)
	var discovery, lists atomic.Int32
	var stalled atomic.Bool
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stalled.Load() {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Reqid", "local-connection-fixture")
		if strings.Contains(r.URL.Path, "query") {
			discovery.Add(1)
			if r.Method != "GET" || r.URL.Query().Get("bucket") != workflow.Bucket {
				t.Errorf("unexpected discovery: %s %s", r.Method, r.URL)
			}
			_, _ = fmt.Fprintf(w, `{"hosts":[{"region":"z0","ttl":1,"rsf":{"domains":[%q]}}]}`, strings.TrimPrefix(server.URL, "http://"))
			return
		}
		lists.Add(1)
		if r.Method != "GET" || r.URL.Path != "/list" || r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("prefix") != "demo/" || r.URL.Query().Get("bucket") != workflow.Bucket || !strings.HasPrefix(r.Header.Get("Authorization"), "Qiniu connection-test-ak:") {
			t.Errorf("unexpected connection request: %s %s", r.Method, r.URL)
		}
		w.WriteHeader(int(status.Load()))
		if status.Load() == 200 {
			_, _ = w.Write([]byte(`{"items":[],"marker":""}`))
		} else {
			_, _ = w.Write([]byte(`{"error":"connection-test-sk must not appear"}`))
		}
	}))
	defer server.Close()
	address, _ := url.Parse(server.URL)
	previous := http.DefaultTransport
	http.DefaultTransport = connectionTransport{address, previous}
	defer func() { http.DefaultTransport = previous }()
	previousSDK := client.DefaultClient.Client
	client.DefaultClient.Client = &http.Client{Transport: http.DefaultTransport}
	defer func() { client.DefaultClient.Client = previousSDK }()
	for _, tt := range []struct{ status, code int }{{200, 0}, {401, 1}, {403, 1}} {
		status.Store(int32(tt.status))
		var out, stderr bytes.Buffer
		code := Run(context.Background(), []string{"test", "--json"}, &out, &stderr)
		if code != tt.code || strings.Contains(out.String()+stderr.String(), workflow.AccessKey) || strings.Contains(out.String()+stderr.String(), workflow.SecretKey) {
			t.Fatalf("status=%d code=%d out=%q err=%q", tt.status, code, out.String(), stderr.String())
		}
		if tt.code != 0 && !strings.Contains(out.String(), domain.AuthFailed) {
			t.Fatalf("incorrect auth classification: %s", out.String())
		}
	}
	if discovery.Load() == 0 || lists.Load() < 3 {
		t.Fatal("did not perform discovery and authenticated HTTP requests")
	}
	status.Store(200)
	t.Setenv("CONNECTION_AK", workflow.AccessKey)
	t.Setenv("CONNECTION_SK", workflow.SecretKey)
	configFile := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(configFile, []byte(`version: 1
currentProfile: relay
profiles:
  relay: {storage: qiniu, maxWorkingBytes: 1048576}
storages:
  qiniu:
    type: qiniu
    bucket: connection-test
    prefix: demo
    downloadOrigin: https://download.invalid
    accessKeyRef: env:CONNECTION_AK
    secretKeyRef: env:CONNECTION_SK
`), 0600); err != nil {
		t.Fatal(err)
	}
	var yamlOut, yamlErr bytes.Buffer
	if code := Run(context.Background(), []string{"test", "--profile", "relay", "--json"}, &yamlOut, &yamlErr); code != 0 {
		t.Fatalf("YAML Qiniu connection: %d %s %s", code, yamlOut.String(), yamlErr.String())
	}
	t.Setenv("CONNECTION_SK", "")
	yamlOut.Reset()
	if code := Run(context.Background(), []string{"test", "--json"}, &yamlOut, &yamlErr); code != 1 || !strings.Contains(yamlOut.String(), domain.AuthFailed) || strings.Contains(yamlOut.String(), "CONNECTION_SK") {
		t.Fatalf("YAML missing credential: %d %s %s", code, yamlOut.String(), yamlErr.String())
	}
	if err := os.Remove(configFile); err != nil {
		t.Fatal(err)
	}
	for _, canceled := range []bool{false, true} {
		stalled.Store(true)
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		if canceled {
			time.AfterFunc(30*time.Millisecond, cancel)
		}
		var out, stderr bytes.Buffer
		start := time.Now()
		code := Run(ctx, []string{"test", "--json"}, &out, &stderr)
		cancel()
		want := 1
		if canceled {
			want = 130
		}
		if code != want || time.Since(start) > 2*time.Second {
			t.Fatalf("canceled=%v code=%d elapsed=%v output=%s", canceled, code, time.Since(start), out.String())
		}
	}
	workflow.Bucket = "discovery-" + strings.ToLower(filepath.Base(home))
	if err := writeWorkflowConfig(filepath.Join(home, "workflow.json"), workflow); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	var discoveryOut, discoveryErr bytes.Buffer
	start := time.Now()
	code := Run(ctx, []string{"test", "--json"}, &discoveryOut, &discoveryErr)
	cancel()
	if code != 1 || time.Since(start) > 2*time.Second {
		t.Fatalf("discovery timeout: %d %s %s", code, discoveryOut.String(), discoveryErr.String())
	}
	stalled.Store(false)
	server.Close()
	var out, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"test", "--json"}, &out, &stderr); code != 1 || !strings.Contains(out.String(), domain.Internal) {
		t.Fatalf("network failure: %d %s %s", code, out.String(), stderr.String())
	}
	t.Logf("read-only HTTP fixture: region queries=%d authenticated lists=%d; auth, network, timeout and cancellation checked", discovery.Load(), lists.Load())
}
