package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	authCookieName = "hdu_kc_auth"
	authTokenBytes = 32
)

type authenticator struct {
	token string
}

func newAuthenticator() (*authenticator, error) {
	token, err := randomToken(authTokenBytes)
	if err != nil {
		return nil, err
	}
	return &authenticator{token: token}, nil
}

func (a *authenticator) tokenString() string {
	return a.token
}

func (a *authenticator) verify(token string) bool {
	candidate := []byte(token)
	expected := []byte(a.token)
	if len(candidate) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare(candidate, expected) == 1
}

func (a *authenticator) authorized(r *http.Request) bool {
	if cookie, err := r.Cookie(authCookieName); err == nil {
		return a.verify(cookie.Value)
	}
	return false
}

func (a *authenticator) setCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    a.token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
		MaxAge:   86400,
	})
}

// csrfOK 要求自定义请求头；浏览器自动携带的 Origin 必须同源。配合
// SameSite=Strict Cookie，可阻止跨站提交配置。
func csrfOK(r *http.Request) bool {
	if r.Header.Get("X-Requested-With") != "HDU-KillCourse" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
			return false
		}
	}
	return true
}

func randomToken(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("生成访问令牌失败: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
