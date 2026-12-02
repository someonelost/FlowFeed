package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"flowfeed/internal/platform"
)

// checkOperations exercises the deployed surface, including the exact frontend
// chunks embedded in the binary. It reads no credentials or business records.
func checkOperations(c *client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	read := func(resource string) ([]byte, http.Header, error) {
		response, err := c.request(ctx, http.MethodGet, resource, nil, nil)
		if err != nil {
			return nil, nil, err
		}
		body, err := readResponse(http.MethodGet, resource, response)
		return body, response.Header, err
	}
	for _, endpoint := range []string{"/healthz", "/readyz"} {
		if _, _, err := read(endpoint); err != nil {
			return err
		}
	}
	var body []byte
	var headers http.Header
	var err error
	var report platform.StatusReport
	for attempt := 0; ; attempt++ {
		body, headers, err = read("/statusz")
		if err != nil {
			return err
		}
		if err := json.Unmarshal(body, &report); err != nil {
			return err
		}
		if report.Components["mysql"].Status == platform.ComponentUp || attempt >= 49 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if report.Scope != "api" || report.GeneratedAt <= 0 || headers.Get("Cache-Control") != "no-store" || report.Components["mysql"].Status != platform.ComponentUp || report.Capabilities["reliable_command_acceptance"] != platform.ComponentUp {
		return fmt.Errorf("cached component diagnostics are not wired or SQL is not available")
	}
	for _, component := range []string{"mysql", "redis", "rabbitmq", "kafka", "media", "outbox"} {
		switch report.Components[component].Status {
		case platform.ComponentUp, platform.ComponentDegraded, platform.ComponentUnavailable, platform.ComponentUnknown:
		default:
			return fmt.Errorf("missing or invalid component diagnostic: %s", component)
		}
	}
	for _, secret := range []string{"@tcp(", "amqp://", "flowfeed_dev", "root_dev_change_me"} {
		if strings.Contains(string(body), secret) {
			return fmt.Errorf("component diagnostics exposed connection configuration")
		}
	}
	body, _, err = read("/build-manifest.json")
	if err != nil {
		return err
	}
	var manifest struct {
		SchemaVersion int    `json:"schemaVersion"`
		Version       string `json:"version"`
		Source        struct {
			SHA256 string `json:"sha256"`
		} `json:"source"`
		Artifacts []struct {
			Path   string `json:"path"`
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return err
	}
	if _, err := hex.DecodeString(manifest.Source.SHA256); err != nil || len(manifest.Source.SHA256) != 64 || manifest.SchemaVersion != 1 || manifest.Version == "" || len(manifest.Artifacts) == 0 || len(manifest.Artifacts) > 256 {
		return fmt.Errorf("invalid deployed frontend provenance")
	}
	seen := make(map[string]bool)
	for _, artifact := range manifest.Artifacts {
		if artifact.Path != path.Clean(artifact.Path) || artifact.Path != "index.html" && !strings.HasPrefix(artifact.Path, "assets/") || seen[artifact.Path] {
			return fmt.Errorf("unsafe or duplicate frontend artifact path")
		}
		seen[artifact.Path] = true
		resource := "/" + artifact.Path
		if artifact.Path == "index.html" {
			resource = "/"
		}
		body, headers, err := read(resource)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(body)
		if int64(len(body)) != artifact.Size || hex.EncodeToString(digest[:]) != artifact.SHA256 {
			return fmt.Errorf("deployed frontend artifact checksum mismatch: %s", artifact.Path)
		}
		if strings.HasSuffix(artifact.Path, ".js") && !strings.Contains(headers.Get("Content-Type"), "javascript") {
			return fmt.Errorf("wrong frontend JavaScript MIME: %s", artifact.Path)
		}
	}
	if !seen["index.html"] {
		return fmt.Errorf("frontend provenance omitted its entry document")
	}
	fmt.Printf("PASS cached capability diagnostics and %d checksum-verified deployed frontend assets\n", len(seen))
	return nil
}
