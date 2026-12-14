package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	ipGeoCacheMaxEntries = 8192
	ipGeoCacheTTL        = 24 * time.Hour
	ipGeoRequestTimeout  = 3500 * time.Millisecond
	ipGeoMaxBodyBytes    = 32 * 1024
)

var ErrInvalidIPAddress = errors.New("无效的 IP 地址")

type ipGeoCacheEntry struct {
	region    string
	expiresAt time.Time
}

type ipGeoResolver struct {
	mu          sync.RWMutex
	cache       map[string]ipGeoCacheEntry
	httpClient  *http.Client
	ip9Endpoint string
	baiduURL    string
	ipAPIURL    string
}

var defaultIpGeoResolver = newIpGeoResolver()

func newIpGeoResolver() *ipGeoResolver {
	return &ipGeoResolver{
		cache: make(map[string]ipGeoCacheEntry),
		httpClient: &http.Client{
			Timeout: ipGeoRequestTimeout,
		},
		ip9Endpoint: "https://ip9.com.cn/get",
		baiduURL:    "https://opendata.baidu.com/api.php",
		ipAPIURL:    "http://ip-api.com/json",
	}
}

// ResolveIPRegion parses and resolves an IPv4 or IPv6 address to a human-readable
// geographic region string, caching positive results in memory.
func ResolveIPRegion(ctx context.Context, rawIP string) (string, error) {
	return defaultIpGeoResolver.Resolve(ctx, rawIP)
}

func (r *ipGeoResolver) Resolve(ctx context.Context, rawIP string) (string, error) {
	trimmed := strings.TrimSpace(rawIP)
	parsed := net.ParseIP(trimmed)
	if parsed == nil {
		return "", ErrInvalidIPAddress
	}

	canonicalIP := parsed.String()
	if isLocalOrPrivateIP(parsed) {
		return "本地/内网", nil
	}

	now := time.Now()
	r.mu.RLock()
	if cached, ok := r.cache[canonicalIP]; ok && now.Before(cached.expiresAt) {
		r.mu.RUnlock()
		return cached.region, nil
	}
	r.mu.RUnlock()

	region, err := r.lookupProviders(ctx, canonicalIP)
	if err != nil {
		return "", err
	}

	r.storeCache(canonicalIP, region, now.Add(ipGeoCacheTTL))
	return region, nil
}

func (r *ipGeoResolver) storeCache(ip string, region string, expiresAt time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.cache) >= ipGeoCacheMaxEntries {
		now := time.Now()
		for k, v := range r.cache {
			if now.After(v.expiresAt) {
				delete(r.cache, k)
			}
		}
		if len(r.cache) >= ipGeoCacheMaxEntries {
			// Clear half of arbitrary entries to bound memory without heavy LRU overhead.
			removed := 0
			for k := range r.cache {
				delete(r.cache, k)
				removed++
				if removed >= ipGeoCacheMaxEntries/2 {
					break
				}
			}
		}
	}
	r.cache[ip] = ipGeoCacheEntry{
		region:    region,
		expiresAt: expiresAt,
	}
}

func isLocalOrPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified()
}

func (r *ipGeoResolver) lookupProviders(ctx context.Context, ip string) (string, error) {
	if r.ip9Endpoint != "" {
		if region, err := r.queryIP9(ctx, ip); err == nil && region != "" {
			return region, nil
		}
	}
	if r.baiduURL != "" {
		if region, err := r.queryBaidu(ctx, ip); err == nil && region != "" {
			return region, nil
		}
	}
	if r.ipAPIURL != "" {
		if region, err := r.queryIPAPI(ctx, ip); err == nil && region != "" {
			return region, nil
		}
	}
	return "", errors.New("暂时无法获取该 IP 归属地")
}

func (r *ipGeoResolver) fetchJSONBytes(ctx context.Context, targetURL string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, ipGeoRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "new-api-ip-geo/1.0")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, ipGeoMaxBodyBytes))
}

type ip9Response struct {
	Ret  int `json:"ret"`
	Data struct {
		Country string `json:"country"`
		Prov    string `json:"prov"`
		City    string `json:"city"`
		Area    string `json:"area"`
		ISP     string `json:"isp"`
	} `json:"data"`
}

func (r *ipGeoResolver) queryIP9(ctx context.Context, ip string) (string, error) {
	targetURL := r.ip9Endpoint + "?ip=" + url.QueryEscape(ip)
	body, err := r.fetchJSONBytes(ctx, targetURL)
	if err != nil {
		return "", err
	}
	var parsed ip9Response
	if err := common.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	if parsed.Ret != 200 {
		return "", fmt.Errorf("ip9 ret %d", parsed.Ret)
	}
	city := strings.TrimSpace(parsed.Data.City)
	if area := strings.TrimSpace(parsed.Data.Area); area != "" && area != city {
		if city != "" {
			city = city + area
		} else {
			city = area
		}
	}
	return formatGeoRegion(parsed.Data.Country, parsed.Data.Prov, city, parsed.Data.ISP), nil
}

type baiduIPResponse struct {
	Status string `json:"status"`
	Data   []struct {
		Location string `json:"location"`
	} `json:"data"`
}

func (r *ipGeoResolver) queryBaidu(ctx context.Context, ip string) (string, error) {
	targetURL := r.baiduURL + "?query=" + url.QueryEscape(ip) + "&co=&resource_id=6006&oe=utf8"
	body, err := r.fetchJSONBytes(ctx, targetURL)
	if err != nil {
		return "", err
	}
	var parsed baiduIPResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Data) == 0 {
		return "", errors.New("empty baidu ip data")
	}
	loc := strings.TrimSpace(parsed.Data[0].Location)
	if loc == "" {
		return "", errors.New("empty baidu location")
	}
	return normalizeCompactLocation(loc), nil
}

type ipAPIResponse struct {
	Status     string `json:"status"`
	Country    string `json:"country"`
	RegionName string `json:"regionName"`
	City       string `json:"city"`
	ISP        string `json:"isp"`
}

func (r *ipGeoResolver) queryIPAPI(ctx context.Context, ip string) (string, error) {
	base := strings.TrimRight(r.ipAPIURL, "/")
	targetURL := base + "/" + url.PathEscape(ip) + "?lang=zh-CN&fields=status,country,regionName,city,isp"
	body, err := r.fetchJSONBytes(ctx, targetURL)
	if err != nil {
		return "", err
	}
	var parsed ipAPIResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	if parsed.Status != "success" {
		return "", errors.New("ip-api lookup failed")
	}
	return formatGeoRegion(parsed.Country, parsed.RegionName, parsed.City, parsed.ISP), nil
}

func formatGeoRegion(country, province, city, isp string) string {
	country = strings.TrimSpace(country)
	province = strings.TrimSpace(province)
	city = strings.TrimSpace(city)
	isp = strings.TrimSpace(isp)

	normProv := strings.TrimSuffix(strings.TrimSuffix(province, "省"), "市")
	normCity := strings.TrimSuffix(city, "市")

	var area string
	switch {
	case province != "" && city != "":
		if province == city || normProv == normCity || strings.HasPrefix(city, province) {
			area = province
		} else {
			area = province + city
		}
	case province != "":
		area = province
	case city != "":
		area = city
	}

	var parts []string
	if country != "" && country != area && country != normProv {
		parts = append(parts, country)
	}
	if area != "" {
		parts = append(parts, area)
	}
	if isp != "" {
		parts = append(parts, isp)
	}
	return strings.Join(parts, " · ")
}

func normalizeCompactLocation(loc string) string {
	fields := strings.Fields(loc)
	if len(fields) == 0 {
		return ""
	}
	// Deduplicate repeated municipality prefix like "北京市北京市" -> "北京市".
	first := fields[0]
	runes := []rune(first)
	if len(runes)%2 == 0 && len(runes) >= 4 {
		half := len(runes) / 2
		if string(runes[:half]) == string(runes[half:]) {
			fields[0] = string(runes[:half])
		}
	}
	return strings.Join(fields, " · ")
}
