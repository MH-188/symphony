// Package linear is the Linear GraphQL tracker adapter (SPEC section 11).
// Query construction is isolated here because the Linear schema can drift; the
// normalized outputs must match the section 4 domain model.
package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Error categories (SPEC section 11.4).
var (
	ErrAPIRequest     = errors.New("linear_api_request")
	ErrAPIStatus      = errors.New("linear_api_status")
	ErrGraphQLErrors  = errors.New("linear_graphql_errors")
	ErrUnknownPayload = errors.New("linear_unknown_payload")
	ErrMissingCursor  = errors.New("linear_missing_end_cursor")
)

// networkTimeout is the per-request timeout (SPEC section 11.2).
const networkTimeout = 30 * time.Second

// Client is a minimal Linear GraphQL client.
type Client struct {
	endpoint string
	apiKey   string
	http     *http.Client
}

// NewClient builds a client. A nil httpClient uses a default with the section
// 11.2 network timeout.
func NewClient(endpoint, apiKey string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: networkTimeout}
	}
	return &Client{endpoint: endpoint, apiKey: apiKey, http: httpClient}
}

type graphqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

type graphqlError struct {
	Message string `json:"message"`
}

// Do executes one GraphQL operation and decodes the `data` field into out. It
// maps transport, status, and GraphQL-error conditions to the section 11.4
// categories.
func (c *Client) Do(ctx context.Context, query string, variables map[string]any, out any) error {
	body, err := json.Marshal(graphqlRequest{Query: query, Variables: variables})
	if err != nil {
		return fmt.Errorf("%w: marshal: %v", ErrAPIRequest, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: build request: %v", ErrAPIRequest, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAPIRequest, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: read body: %v", ErrAPIRequest, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %d: %s", ErrAPIStatus, resp.StatusCode, truncate(string(raw), 512))
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []graphqlError  `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("%w: %v", ErrUnknownPayload, err)
	}
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("%w: %s", ErrGraphQLErrors, envelope.Errors[0].Message)
	}
	if len(envelope.Data) == 0 {
		return fmt.Errorf("%w: missing data", ErrUnknownPayload)
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("%w: decode data: %v", ErrUnknownPayload, err)
	}
	return nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
