package service

import (
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayHeaderTimeoutConfiguration(t *testing.T) {
	oldHeader, oldTotal := common.RelayResponseHeaderTimeout, common.RelayTimeout
	oldClient, oldProtected := httpClient, ssrfProtectedHTTPClient
	t.Cleanup(func() {
		common.RelayResponseHeaderTimeout, common.RelayTimeout = oldHeader, oldTotal
		httpClient, ssrfProtectedHTTPClient = oldClient, oldProtected
		ResetProxyClientCache()
	})
	common.RelayTimeout = 0
	for _, tc := range []struct {
		name    string
		seconds int
		want    time.Duration
	}{
		{"enabled", 1800, 30 * time.Minute},
		{"disabled", 0, 0},
		{"negative", -1, 0},
		{"overflow", math.MaxInt, time.Duration(math.MaxInt64/int64(time.Second)) * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.RelayResponseHeaderTimeout = tc.seconds
			ResetProxyClientCache()
			InitHttpClient()
			for _, proxyURL := range []string{"", "http://localhost:8080", "https://localhost:8080", "socks5://localhost:1080", "socks5h://localhost:1080"} {
				client, err := GetHttpClientWithProxy(proxyURL)
				require.NoError(t, err)
				transport, ok := client.Transport.(*http.Transport)
				require.True(t, ok)
				assert.Equal(t, tc.want, transport.ResponseHeaderTimeout, proxyURL)
				assert.Zero(t, client.Timeout, "header timeout must not impose a deadline on the response body")
			}
		})
	}
}
