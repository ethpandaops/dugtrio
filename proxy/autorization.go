package proxy

import (
	"encoding/base64"
	"net/http"
	"strings"
)

func (proxy *BeaconProxy) CheckAuthorization(r *http.Request) (string, bool) {
	requireAuth := proxy.config.Auth != nil && proxy.config.Auth.Required

	// Check for API key in X-Dugtrio-Secret-Token header first
	apiKey := r.Header.Get("X-Dugtrio-Secret-Token")
	if apiKey != "" && proxy.config.Auth != nil {
		for _, key := range proxy.config.Auth.ApiKeys {
			if key.Key == apiKey {
				return key.Name, true
			}
		}
		// API key provided but invalid
		return "", !requireAuth
	}

	// Fall back to Basic Auth
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		return "", !requireAuth
	}

	if proxy.config.Auth == nil {
		return "", !requireAuth
	}

	// Check the auth type
	if !strings.HasPrefix(authHeader, "Basic ") {
		return "", !requireAuth
	}

	// decode the header
	decoded, err := base64.StdEncoding.DecodeString(authHeader[6:])
	if err != nil {
		return "", !requireAuth
	}

	// split the header into user and password (the password may contain colons)
	user, password, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return "", !requireAuth
	}

	// check the password
	if proxy.config.Auth.Password == "" || password != proxy.config.Auth.Password {
		return "", !requireAuth
	}

	return user, true
}
