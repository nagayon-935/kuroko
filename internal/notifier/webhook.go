package notifier

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"time"
)

// httpClient is used for all webhook requests. A bounded timeout prevents an
// unreachable or slow webhook from hanging session start/end indefinitely.
var httpClient = &http.Client{Timeout: 10 * time.Second}

// withoutURL drops the request URL from an HTTP client or URL parse error.
// A webhook URL carries its secret token, and these errors are printed to
// the terminal, where a screen share or a pasted transcript would leak it.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("webhook request failed: %w", urlErr.Err)
	}
	return err
}

func doRequest(req *http.Request) error {
	resp, err := httpClient.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned %d", resp.StatusCode)
	}
	return nil
}

func postJSON(webhookURL string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return withoutURL(err)
	}
	req.Header.Set("Content-Type", "application/json")
	return doRequest(req)
}

// postMultipart posts a Discord-style multipart message: payloadJSON as the
// payload_json field and content as the attached file filename.
func postMultipart(webhookURL string, payloadJSON []byte, filename, content string) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	pw, err := mw.CreateFormField("payload_json")
	if err != nil {
		return fmt.Errorf("creating payload_json field: %w", err)
	}
	if _, err := pw.Write(payloadJSON); err != nil {
		return fmt.Errorf("writing payload_json field: %w", err)
	}
	fw, err := mw.CreateFormFile("files[0]", filename)
	if err != nil {
		return fmt.Errorf("creating file field: %w", err)
	}
	if _, err := io.WriteString(fw, content); err != nil {
		return fmt.Errorf("writing file field: %w", err)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("closing multipart writer: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, webhookURL, &buf)
	if err != nil {
		return withoutURL(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return doRequest(req)
}
