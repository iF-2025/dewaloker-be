package aiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/iF-2025/dewaloker-be/internal/market"
	"github.com/iF-2025/dewaloker-be/internal/vacancy"
)

type Client struct {
	baseURL string
	http    *http.Client
	tidying chan struct{}
}

func (c *Client) ReviewCV(ctx context.Context, contentType string, data []byte) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/review-cv", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	client := *c.http
	client.Timeout = 0
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body := io.LimitReader(response.Body, 32*1024)
	if response.StatusCode == http.StatusUnprocessableEntity {
		var invalid struct{ Detail string }
		if json.NewDecoder(body).Decode(&invalid) == nil && invalid.Detail != "" && len(invalid.Detail) < 300 {
			return nil, market.InvalidDocument{Message: invalid.Detail}
		}
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CV review returned %d", response.StatusCode)
	}
	var output json.RawMessage
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&output); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, errors.New("invalid CV review response")
	}
	return output, nil
}

func (c *Client) Extract(ctx context.Context, contentType string, data []byte) (vacancy.Extraction, error) {
	ctx, cancel := context.WithTimeout(ctx, 67*time.Second)
	defer cancel()
	var result vacancy.Extraction
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/extract", bytes.NewReader(data))
	if err != nil {
		return result, err
	}
	request.Header.Set("Content-Type", contentType)
	client := *c.http
	client.Timeout = 0
	response, err := client.Do(request)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnprocessableEntity {
		var invalid struct {
			Detail struct{ Code string }
		}
		if json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&invalid) == nil &&
			invalid.Detail.Code == "multiple_vacancies" {
			return result, vacancy.ErrMultipleVacancies
		}
		if contentType != "application/json" {
			return result, vacancy.ErrInvalidPoster
		}
	}
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("extraction returned %d", response.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 512*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return result, err
	}
	if !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return result, errors.New("unexpected content after extraction")
	}
	return result, nil
}

func New(baseURL string, timeout time.Duration) *Client {
	return &Client{baseURL: baseURL, tidying: make(chan struct{}, 1), http: &http.Client{Timeout: timeout, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (c *Client) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health/ready", nil)
	if err != nil {
		return err
	}
	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("AI service returned %d", response.StatusCode)
	}
	var body struct {
		Service string `json:"service"`
		Status  string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&body); err != nil {
		return err
	}
	if body.Service != "dewaloker-ai" || body.Status != "ok" {
		return fmt.Errorf("unexpected AI health response")
	}
	return nil
}

// Suggest asks the AI service to tidy requirements and application text using only the
// source. One request runs at a time; a second gets ErrSuggestionsBusy.
func (c *Client) Suggest(ctx context.Context, source string, fields vacancy.Fields) (vacancy.Suggestion, error) {
	select {
	case c.tidying <- struct{}{}:
		defer func() { <-c.tidying }()
	default:
		return vacancy.Suggestion{}, vacancy.ErrSuggestionsBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	payload, err := json.Marshal(map[string]string{
		"source_text":  source,
		"requirements": fields["requirements"],
		"application":  fields["application"],
	})
	if err != nil {
		return vacancy.Suggestion{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/tidy", bytes.NewReader(payload))
	if err != nil {
		return vacancy.Suggestion{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	client := *c.http
	client.Timeout = 0
	response, err := client.Do(request)
	if err != nil {
		return vacancy.Suggestion{}, err
	}
	defer response.Body.Close()
	body := io.LimitReader(response.Body, 64*1024)
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Detail struct{ Code string }
		}
		_ = json.NewDecoder(body).Decode(&failure)
		switch {
		case response.StatusCode == http.StatusServiceUnavailable && failure.Detail.Code == "llm_disabled":
			return vacancy.Suggestion{}, vacancy.ErrSuggestionsDisabled
		case response.StatusCode == http.StatusUnprocessableEntity && failure.Detail.Code == "llm_rejected":
			return vacancy.Suggestion{}, vacancy.ErrSuggestionRejected
		}
		return vacancy.Suggestion{}, fmt.Errorf("tidy returned %d", response.StatusCode)
	}
	var result vacancy.Suggestion
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return vacancy.Suggestion{}, errors.New("invalid tidy response")
	}
	return result, nil
}
