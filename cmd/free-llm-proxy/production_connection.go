package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func productionHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       4 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func productionOrigin(address string) (string, error) {
	origin, err := url.Parse(strings.TrimSpace(address))
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
		origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || origin.RawPath != "" {
		return "", errors.New("Enter an HTTPS router URL.")
	}
	switch origin.Path {
	case "", "/", "/v1", "/v1/":
		origin.Path = ""
	default:
		return "", errors.New("Use the router origin or its /v1 endpoint.")
	}
	return origin.String(), nil
}

func checkProductionURL(ctx context.Context, address, key string, client *http.Client) (string, error) {
	origin, err := productionOrigin(address)
	if err != nil {
		return "", err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("Enter the private API key.")
	}
	if err := verifyProductionConnection(ctx, client, origin, key); err != nil {
		return "", err
	}
	return origin + "/v1", nil
}

func verifyProductionConnection(ctx context.Context, client *http.Client, address, key string) error {
	path := address + "/health"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return errors.New("The router URL is invalid.")
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("Could not reach the production router.")
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("The router must reject anonymous connections (HTTP %d).", response.StatusCode)
	}

	authenticated := request.Clone(ctx)
	authenticated.Header.Set("Authorization", "Bearer "+key)
	response, err = client.Do(authenticated)
	if err != nil {
		return errors.New("Could not reach the production router.")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return errors.New("The router rejected the private API key.")
	}
	var health struct{ Status string }
	if response.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&health) != nil || health.Status != "ok" {
		return errors.New("The router did not return a valid health response.")
	}
	return nil
}

func waitForProtectedProduction(ctx context.Context, address string) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client := productionHTTPClient()
	if strings.HasPrefix(address, "http://127.0.0.1:") {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		defer transport.CloseIdleConnections()
		client.Transport = transport
	}
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := requireProductionKey(ctx, client, address)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("The production router did not become ready: %w", err)
		case <-ticker.C:
		}
	}
}

func requireProductionKey(ctx context.Context, client *http.Client, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/health", nil)
	if err != nil {
		return errors.New("The router URL is invalid.")
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("Could not reach the production router.")
	}
	defer response.Body.Close()
	var body struct{ Error struct{ Code string } }
	if response.StatusCode != http.StatusUnauthorized ||
		json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&body) != nil ||
		body.Error.Code != "invalid_api_key" {
		return fmt.Errorf("The router must reject anonymous connections (HTTP %d).", response.StatusCode)
	}
	return nil
}
