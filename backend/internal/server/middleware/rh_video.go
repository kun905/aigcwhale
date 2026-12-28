package middleware

import (
	"net/http"
	"strings"
)

// Match the same four Ark mounts as gateway.go. A video key is never
// a general purpose OpenAI key, even if the request body omits the model.
func rhVideoAllowed(method, path string) bool {
	if method == http.MethodGet {
		switch path {
		case "/models", "/v1/models", "/v1/usage", "/v1/sub2api/billing":
			return true
		}
	}
	for _, prefix := range []string{"/api/v3", "/v3", "/v1", ""} {
		base := prefix + "/contents/generations/tasks"
		if method == http.MethodPost && path == base {
			return true
		}
		if method == http.MethodGet && strings.HasPrefix(path, base+"/rhv_") && !strings.Contains(strings.TrimPrefix(path, base+"/"), "/") {
			return true
		}
	}
	return false
}
