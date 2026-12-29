package webserver

import (
	"crypto/subtle"
	"net/http"
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/knadh/koanf/v2"
)

const (
	authRoleKey      = "checkrr.authRole"
	authRoleFull     = "full"
	authRoleReadOnly = "readonly"
)

type AuthConfig struct {
	APIKey         string
	ReadOnlyAPIKey string
	BypassCIDRs    []netip.Prefix
	RawBypassCIDRs []string
}

func parseAuthConfig(conf *koanf.Koanf) AuthConfig {
	ac := AuthConfig{
		BypassCIDRs:    []netip.Prefix{},
		RawBypassCIDRs: []string{},
	}
	if conf == nil {
		return ac
	}
	ac.APIKey = strings.TrimSpace(conf.String("apikey"))
	ac.ReadOnlyAPIKey = strings.TrimSpace(conf.String("apikey_readonly"))
	for _, raw := range conf.Strings("auth.bypasscidrs") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if pfx, err := netip.ParsePrefix(raw); err == nil {
			ac.BypassCIDRs = append(ac.BypassCIDRs, pfx)
			ac.RawBypassCIDRs = append(ac.RawBypassCIDRs, pfx.String())
		} else if addr, err := netip.ParseAddr(raw); err == nil {
			bits := 32
			if addr.Is6() {
				bits = 128
			}
			pfx := netip.PrefixFrom(addr, bits)
			ac.BypassCIDRs = append(ac.BypassCIDRs, pfx)
			ac.RawBypassCIDRs = append(ac.RawBypassCIDRs, pfx.String())
		}
	}
	return ac
}

func (a AuthConfig) Enabled() bool {
	return a.APIKey != "" || a.ReadOnlyAPIKey != ""
}

func (a AuthConfig) matchesBypass(clientIP string) bool {
	if len(a.BypassCIDRs) == 0 || clientIP == "" {
		return false
	}
	addr, err := netip.ParseAddr(clientIP)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, pfx := range a.BypassCIDRs {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func extractToken(r *http.Request) string {
	if key := strings.TrimSpace(r.Header.Get("X-Api-Key")); key != "" {
		return key
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	return ""
}

func secureEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// authMiddleware enforces API keys when configured. allowReadOnlyPost allows
// readonly keys on POST requests (used for the MCP endpoint, which enforces
// per-tool write restrictions internally).
func (w *Webserver) authMiddleware(allowReadOnlyPost bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !w.auth.Enabled() {
			c.Set(authRoleKey, authRoleFull)
			c.Next()
			return
		}

		if w.auth.matchesBypass(c.ClientIP()) {
			c.Set(authRoleKey, authRoleFull)
			c.Next()
			return
		}

		token := extractToken(c.Request)
		if token == "" {
			writeErr(c, http.StatusUnauthorized, "unauthorized", "API key required (X-Api-Key header or Authorization: Bearer)")
			c.Abort()
			return
		}

		if secureEqual(token, w.auth.APIKey) {
			c.Set(authRoleKey, authRoleFull)
			c.Next()
			return
		}

		if secureEqual(token, w.auth.ReadOnlyAPIKey) {
			m := c.Request.Method
			isRead := m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
			if isRead || (allowReadOnlyPost && m == http.MethodPost) {
				c.Set(authRoleKey, authRoleReadOnly)
				c.Next()
				return
			}
			writeErr(c, http.StatusForbidden, "forbidden", "read-only API key cannot perform write actions")
			c.Abort()
			return
		}

		writeErr(c, http.StatusUnauthorized, "unauthorized", "invalid API key")
		c.Abort()
	}
}

func isFullAccess(c *gin.Context) bool {
	role, _ := c.Get(authRoleKey)
	return role == authRoleFull
}
