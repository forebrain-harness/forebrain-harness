// models.go asks QKey's relay which models it serves and turns the answer
// into the offers a sign-in unlocks.
//
// The ids are the relay's own: the relay mixes vendor models and its own
// slot ids, and the plugin keeps no mapping of its own — the id a user
// picks is the id the relay is asked for.
package qkey

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
)

// catalogTimeout bounds the catalogue request.
const catalogTimeout = 30 * time.Second

// relayCatalog is the relay's own catalogue.
type relayCatalog struct {
	Object string `json:"object"`
	Data   []struct {
		ID     string `json:"id"`
		Object string `json:"object"`
	} `json:"data"`
}

// fetchCatalog asks the relay which models it serves and answers their ids
// in the order the relay lists them. The refresh reads the credential out of
// QKey's own store again when the relay refuses the one it holds.
func fetchCatalog(ctx context.Context, credential Credential, refresh func(context.Context) (Credential, error)) ([]string, error) {
	body := []byte("{}")
	client := &http.Client{Timeout: catalogTimeout}
	resp, err := relaySend(ctx, credential, refresh, func(credential Credential) (*http.Response, error) {
		// The signing pair comes from the credential this call is handed:
		// the retry after a refusal carries the credential that was read out
		// of QKey's store again, and it must be signed with that credential's
		// token, not the one the first attempt used.
		code, token, ok := credential.signingPair()
		if !ok {
			return nil, errNoToken
		}
		call := newRelayCall(credential.Device, code, "", relayActionModels,
			newRequestID(relayCatalogPrefix), body, token, time.Now())
		header, err := call.headers()
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, relayBase+"/models", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header = header
		return client.Do(req)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return parseCatalog(raw)
}

// parseCatalog reads the relay's catalogue and answers the model ids in the
// order the relay lists them.
func parseCatalog(raw []byte) ([]string, error) {
	var catalog relayCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, errors.New("qkey: the relay catalogue is not the answer this build reads")
	}
	ids := make([]string, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		if id := strings.TrimSpace(entry.ID); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("qkey: the relay catalogue lists no model")
	}
	return ids, nil
}

// offersFromCatalog turns the relay's catalogue into one offer per model.
// The listing says nothing about a model's capabilities, so the offer
// claims nothing either: the catalog answers.
func offersFromCatalog(ids []string) []subscription.Offer {
	offers := make([]subscription.Offer, 0, len(ids))
	for _, id := range ids {
		offers = append(offers, subscription.Offer{
			Subscription: "qkey",
			Provider:     "qkey",
			Model:        id,
			Name:         id,
			BaseURL:      relayBaseURL,
			APIPath:      "/chat/completions",
		})
	}
	return offers
}
