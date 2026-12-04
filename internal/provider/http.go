package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
)

// doJSON POSTs a JSON body and decodes a JSON reply, mapping every failure to *Error.
func doJSON(ctx context.Context, c *http.Client, name, url string, headers map[string]string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return &Error{Provider: name, Kind: KindPermanent, Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return &Error{Provider: name, Kind: KindPermanent, Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		var opErr *net.OpError
		// A failed dial means the request never reached the provider.
		notProcessed := errors.As(err, &opErr) && opErr.Op == "dial"
		return &Error{Provider: name, Kind: KindTransient, NotProcessed: notProcessed, Err: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return StatusError(name, resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &Error{Provider: name, Status: 200, Kind: KindTransient, Err: fmt.Errorf("malformed response: %w", err)}
	}
	return nil
}
