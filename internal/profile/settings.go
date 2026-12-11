package profile

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"gopurr/internal/localize"
)

func (s *Store) SetProxyURL(fn func() *url.URL) { s.mu.Lock(); s.proxyURL = fn; s.mu.Unlock() }

func (s *Store) fetchProfile(p Profile) ([]byte, Info, string, error) {
	return s.fetchProfileContext(context.Background(), p)
}
func (s *Store) fetchProfileContext(ctx context.Context, p Profile) ([]byte, Info, string, error) {
	var proxy *url.URL
	if p.UseProxy {
		s.mu.Lock()
		fn := s.proxyURL
		s.mu.Unlock()
		if fn != nil {
			proxy = fn()
		}
		if proxy == nil {
			return nil, Info{}, "", fmt.Errorf("%s", localize.Text("使用代理更新需要先启动内核，请启动后重试或关闭此选项"))
		}
	}
	return fetchWithContext(ctx, p.URL, p.UserAgent, proxy)
}

// ExportFileName turns a profile name into a safe .yaml file name for the
// system save dialog: path separators and control characters are replaced,
// and the result is capped so it fits common filesystems.
func ExportFileName(name string) string {
	var b []rune
	for _, r := range name {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b = append(b, '-')
		case r < 0x20 || r == 0x7f:
			// Drop control characters instead of leaving holes in the name.
		default:
			b = append(b, r)
		}
	}
	if len(b) > 80 {
		b = b[:80]
	}
	base := strings.Trim(strings.TrimSpace(string(b)), ". ")
	if base == "" {
		base = "profile"
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") {
		return base
	}
	return base + ".yaml"
}

func ValidateSettings(p Profile) error {
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("%s", localize.Text("请填写配置名称"))
	}
	if !p.IsFile() && !p.IsAggregate() {
		u, err := url.Parse(p.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || strings.ContainsAny(p.URL, " \t\r\n") {
			return fmt.Errorf("%s", localize.Text("请输入完整的 HTTP 或 HTTPS 订阅链接"))
		}
		if strings.ContainsAny(p.UserAgent, "\r\n") || len(p.UserAgent) > 512 {
			return fmt.Errorf("%s", localize.Text("UA 不能包含换行，且不能超过 512 字节"))
		}
		if p.UpdateHours != nil && (*p.UpdateHours < 0 || *p.UpdateHours > 8760) {
			return fmt.Errorf("%s", localize.Text("更新间隔须为 0–8760 小时；0 表示关闭"))
		}
	}
	return nil
}

// Edit changes only source metadata. Cached YAML and the active selection stay
// intact until the next successful refresh, even when the URL is changed.
func (s *Store) Edit(p Profile) error {
	if err := ValidateSettings(p); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, old := range s.Items {
		if old.ID != p.ID {
			continue
		}
		next := old
		next.Name = strings.TrimSpace(p.Name)
		if !old.IsAggregate() {
			next.URL, next.UserAgent, next.UpdateHours, next.UseProxy = p.URL, p.UserAgent, p.UpdateHours, p.UseProxy
		}
		s.Items[i] = next
		if err := s.save(); err != nil {
			s.Items[i] = old
			return err
		}
		return nil
	}
	return fmt.Errorf("%s", localize.Text("没有这个订阅"))
}
