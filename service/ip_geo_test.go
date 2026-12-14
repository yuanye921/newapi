package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveLocalAndInvalidIPs(t *testing.T) {
	r := newIpGeoResolver()
	r.ip9Endpoint = ""
	r.baiduURL = ""
	r.ipAPIURL = ""

	cases := []struct {
		name    string
		input   string
		want    string
		wantErr error
	}{
		{name: "empty", input: "", wantErr: ErrInvalidIPAddress},
		{name: "hostname rejected", input: "example.com", wantErr: ErrInvalidIPAddress},
		{name: "malformed ipv4", input: "999.1.1.1", wantErr: ErrInvalidIPAddress},
		{name: "ipv4 loopback", input: "127.0.0.1", want: "本地/内网"},
		{name: "ipv6 loopback", input: "::1", want: "本地/内网"},
		{name: "rfc1918 10/8", input: "10.0.0.8", want: "本地/内网"},
		{name: "rfc1918 192.168/16 with spaces", input: "  192.168.1.25  ", want: "本地/内网"},
		{name: "ipv6 unique local", input: "fd00::1234", want: "本地/内网"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.Resolve(context.Background(), tc.input)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestIPGeoResolverFallbackAndCache(t *testing.T) {
	var primaryCalls atomic.Int32
	var fallbackCalls atomic.Int32

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		primaryCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer primarySrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fallbackCalls.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"status":"0","data":[{"location":"北京市北京市 腾讯云"}]}`))
	}))
	defer fallbackSrv.Close()

	r := newIpGeoResolver()
	r.httpClient = primarySrv.Client()
	r.ip9Endpoint = primarySrv.URL
	r.baiduURL = fallbackSrv.URL
	r.ipAPIURL = ""

	region, err := r.Resolve(context.Background(), "82.156.90.32")
	require.NoError(t, err)
	assert.Equal(t, "北京市 · 腾讯云", region)
	assert.Equal(t, int32(1), primaryCalls.Load())
	assert.Equal(t, int32(1), fallbackCalls.Load())

	// Second lookup for the same IP must hit the in-memory cache without network I/O.
	cachedRegion, err := r.Resolve(context.Background(), "82.156.90.32")
	require.NoError(t, err)
	assert.Equal(t, "北京市 · 腾讯云", cachedRegion)
	assert.Equal(t, int32(1), primaryCalls.Load())
	assert.Equal(t, int32(1), fallbackCalls.Load())
}

func TestFormatGeoRegion(t *testing.T) {
	cases := []struct {
		name     string
		country  string
		province string
		city     string
		isp      string
		want     string
	}{
		{
			name:     "deduplicate municipality",
			country:  "中国",
			province: "北京",
			city:     "北京市",
			isp:      "腾讯云",
			want:     "中国 · 北京 · 腾讯云",
		},
		{
			name:     "combine province and distinct city",
			country:  "中国",
			province: "广东",
			city:     "深圳",
			isp:      "中国电信",
			want:     "中国 · 广东深圳 · 中国电信",
		},
		{
			name:     "overseas without city",
			country:  "美国",
			province: "纽约州",
			city:     "",
			isp:      "AT&T",
			want:     "美国 · 纽约州 · AT&T",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, formatGeoRegion(tc.country, tc.province, tc.city, tc.isp))
		})
	}
}
