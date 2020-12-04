package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

func TestServeHTTP(t *testing.T) {
	const (
		headerKey = "K" // needs to be all caps
		headerVal = "v"
	)

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add(headerKey, headerVal)
		fmt.Fprintln(w, "hello there")
	}))
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}

	savedGCSHost := gcsHost
	defer func() {
		gcsHost = savedGCSHost
	}()
	gcsHost = serverURL.Host

	tests := []struct {
		name          string
		restrictAddrs bool
		ignoreHeaders bool
		wantStatus    int
	}{
		{
			name:       "success",
			wantStatus: http.StatusOK,
		},
		{
			name:          "restricted address returns forbidden",
			restrictAddrs: true,
			ignoreHeaders: true,
			wantStatus:    http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rh := redirectHandler{client: server.Client(), restrictAddrs: tt.restrictAddrs, limiters: new(sync.Map)}
			req := httptest.NewRequest("", "http://gcsproxy", nil)
			respWriter := httptest.NewRecorder()
			rh.ServeHTTP(respWriter, req)
			res := respWriter.Result()
			if res.StatusCode != tt.wantStatus {
				t.Errorf("rh.Serve() returned status %s, want %d", res.Status, tt.wantStatus)
			}
			if !tt.ignoreHeaders {
				gotVals, ok := res.Header[headerKey]
				if !ok || len(gotVals) != 1 || gotVals[0] != headerVal {
					t.Errorf("res.Header is %v, missing {%s: %s}", res.Header, headerKey, headerVal)
				}
			}
		})
	}
}
