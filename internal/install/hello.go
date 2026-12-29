package install

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
)

// Hello asks the Front Door who it is.
func Hello(ctx context.Context, d paths.Dirs, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	url := "http://" + net.JoinHostPort("127.0.0.1", Env(d, "NOVA_PORT", "8443")) + "/api/v1/hello"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return fmt.Errorf("the interface does not answer: %w", err)
	}
	defer res.Body.Close()
	var h struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&h); err != nil || res.StatusCode != http.StatusOK {
		return fmt.Errorf("the interface answers with %s", res.Status)
	}
	if version != "" && h.Version != version {
		return fmt.Errorf("version %s answers instead of %s", h.Version, version)
	}
	return nil
}
