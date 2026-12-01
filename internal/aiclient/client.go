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
	return &Client{baseURL: baseURL, http: &http.Client{Timeout: timeout, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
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
