package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func TestServeHTTP(t *testing.T) {
	const (
		headerKey = "K" // needs to be all caps
		headerVal = "v"
	)

	var errorsToReturn []int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(errorsToReturn) > 0 {
			http.Error(w, "oops", errorsToReturn[0])
			errorsToReturn = errorsToReturn[1:]
			return
		}
		w.Header().Add(headerKey, headerVal)
		fmt.Fprintln(w, "hello there")
	}))
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}

	savedGCSHost := gcsHost
	savedRetryBackoff := retryBackoff
	defer func() {
		gcsHost = savedGCSHost
		retryBackoff = savedRetryBackoff
	}()
	gcsHost = serverURL.Host
	retryBackoff = time.Nanosecond

	tests := []struct {
		name          string
		restrictAddrs bool
		serverErrors  []int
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
		{
			name:         "retries on server error",
			serverErrors: []int{http.StatusNotFound, http.StatusBadGateway, http.StatusTooManyRequests},
			wantStatus:   http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rh := redirectHandler{client: server.Client(), restrictAddrs: tt.restrictAddrs, limiters: new(sync.Map)}
			respWriter := httptest.NewRecorder()
			errorsToReturn = tt.serverErrors
			rh.ServeHTTP(respWriter, httptest.NewRequest("", "http://gcsproxy", nil))
			res := respWriter.Result()
			if res.StatusCode != tt.wantStatus {
				t.Errorf("rh.Serve() returned status %s, want %d", res.Status, tt.wantStatus)
			}
			if len(errorsToReturn) != 0 {
				t.Errorf("rh.Serve() did not consume all errors. Remaining: %v", errorsToReturn)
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
