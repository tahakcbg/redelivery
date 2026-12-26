package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"github.com/tahakcbg/redelivery/internal/queue"
	"github.com/tahakcbg/redelivery/internal/receiver"
	"github.com/tahakcbg/redelivery/internal/trace"
)

const maxReplyBytes = 1 << 10

type verdict int

const (
	unknown verdict = iota
	accepted
	refused
)

type response struct {
	verdict  verdict
	answered bool
	outcome  string
	detail   string
}

type client struct {
	url  string
	http *http.Client
}

func newClient(url string, timeout time.Duration) *client {
	return &client{
		url: url,
		http: &http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			// net/http resends requests that carry an Idempotency-Key when a
			// reused connection closes. One connection per attempt prevents it.
			Transport: &http.Transport{DisableKeepAlives: true},
		},
	}
}

func (c *client) post(ctx context.Context, claim queue.Claim, policy trace.Policy) response {
	body, err := json.Marshal(receiver.Usage{RequestID: claim.ID, Units: claim.Units})
	if err != nil {
		return response{outcome: "request_invalid", detail: err.Error()}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return response{outcome: "request_invalid", detail: err.Error()}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(receiver.AttemptHeader, strconv.Itoa(claim.Attempt))
	if policy == trace.Keyed {
		request.Header.Set(receiver.KeyHeader, claim.ID)
	}
	reply, err := c.http.Do(request)
	if err != nil {
		return failed(err)
	}
	content, err := io.ReadAll(io.LimitReader(reply.Body, maxReplyBytes+1))
	if err := errors.Join(err, reply.Body.Close()); err != nil {
		return failed(err)
	}
	return answered(reply.StatusCode, content)
}

func answered(status int, content []byte) response {
	result := response{answered: true, outcome: strconv.Itoa(status)}
	switch {
	case status == http.StatusOK:
		recorded, err := parseReply(content)
		if err != nil {
			result.detail = err.Error()
			return result
		}
		result.verdict = accepted
		result.detail = fmt.Sprintf("recorded: %t", recorded)
	case status >= 400 && status < 500:
		result.verdict = refused
		result.detail = http.StatusText(status)
	default:
		result.detail = http.StatusText(status)
	}
	return result
}

func parseReply(content []byte) (recorded bool, err error) {
	if len(content) > maxReplyBytes {
		return false, fmt.Errorf("reply exceeds %d bytes", maxReplyBytes)
	}
	var reply struct {
		Recorded *bool `json:"recorded"`
	}
	if err := json.Unmarshal(content, &reply); err != nil || reply.Recorded == nil {
		return false, errors.New("reply does not say whether it was recorded")
	}
	return *reply.Recorded, nil
}

func failed(err error) response {
	if transport, ok := errors.AsType[*url.Error](err); ok {
		err = transport.Err
	}
	var timeout net.Error
	switch {
	case errors.As(err, &timeout) && timeout.Timeout():
		return response{outcome: "timeout", detail: "no response before the deadline"}
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET):
		return response{outcome: "connection_closed", detail: "connection closed before a response"}
	case errors.Is(err, syscall.ECONNREFUSED):
		return response{outcome: "connection_refused", detail: "receiver is not listening"}
	}
	return response{outcome: "request_failed", detail: "request ended without a response"}
}
