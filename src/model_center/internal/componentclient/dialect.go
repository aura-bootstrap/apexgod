package componentclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/aura-bootstrap/apexgod_model_center/internal/componentprotocol"
)

func (c *Client) StartDialect(ctx context.Context, req componentprotocol.DialectStartRequest) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPost, "/v1/dialect/start", raw)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, componentprotocol.MaxControlJSON))
	return nil
}

func (c *Client) StopDialect(ctx context.Context) error {
	resp, err := c.do(ctx, http.MethodPost, "/v1/dialect/stop", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, componentprotocol.MaxControlJSON))
	return nil
}

func (c *Client) DialectHealth(ctx context.Context) error {
	resp, err := c.do(ctx, http.MethodGet, "/v1/dialect/health", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, componentprotocol.MaxControlJSON))
	return nil
}

func (c *Client) DialectConvert(ctx context.Context, req componentprotocol.DialectConvertRequest) (componentprotocol.DialectConvertResponse, error) {
	var out componentprotocol.DialectConvertResponse
	raw, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	resp, err := c.do(ctx, http.MethodPost, "/v1/dialect/convert", raw)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, responseError(resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, componentprotocol.DialectMaxResponseBytes+1))
	if err != nil || len(body) == 0 || len(body) > componentprotocol.DialectMaxResponseBytes {
		return out, errors.New("component_response_invalid")
	}
	if componentprotocol.StrictJSON(body, &out) != nil || out.Protocol != componentprotocol.DialectHTTPv1 || out.WavBase64 == "" {
		return out, errors.New("component_response_invalid")
	}
	return out, nil
}
