// Package inventory is inventory_client.py, inventory_view.py and inventory_api.py: what the household inventory may
// read from the budget, and which things a booking or an investment became, asked with the viewer's own hub token.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// timeout is Python's.
	timeout = 5 * time.Second
	// maxAnswer is the longest answer taken (Python has no limit).
	maxAnswer = 1 << 20
)

// Client asks the inventory. URL is how the backend reaches it (INVENTORY_URL); Transport nil is the default one.
type Client struct {
	URL       string
	Transport http.RoundTripper
	// Timeout is how long the whole request may take (0: Python's 5 seconds); a test gives a shorter one.
	Timeout time.Duration
}

// Unavailable says that the inventory doesn't answer usefully: down, timeout, any status but 200, garbage. Its text is
// only the kind of failure: the request carries the person's login.
type Unavailable string

func (u Unavailable) Error() string { return string(u) }

// Thing is one of the inventory's things.
type Thing struct{ ID, Name string }

// Answer is what the inventory says of a booking or investment: the things the person sees, and how many they don't.
type Answer struct {
	Visible []Thing
	Hidden  int64
}

// Quote is urllib.parse.quote with safe="": everything but letters, digits and "_.-~" percent-encoded.
func Quote(s string) string {
	// QueryEscape differs only in the space, which it writes as "+"; a "+" itself it writes as %2B
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// Links asks which things were made of the booking or the investment ("": not asked for).
func (c Client) Links(ctx context.Context, token, transactionID, assetID string) (Answer, error) {
	var query []string
	for _, p := range [][2]string{{"transaction", transactionID}, {"asset", assetID}} {
		if p[1] != "" {
			query = append(query, p[0]+"="+Quote(p[1]))
		}
	}
	target := strings.TrimRight(c.URL, "/") + "/api/budget-links?" + strings.Join(query, "&")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Answer{}, Unavailable("bad address")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	limit := c.Timeout
	if limit == 0 {
		limit = timeout
	}
	client := http.Client{
		Transport: c.Transport, Timeout: limit,
		// A redirect comes back as its status: following it would carry the person's token to wherever it points
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return Answer{}, failure(err)
	}
	defer response.Body.Close()
	// 3xx is a misconfigured address, 4xx a login or access the inventory refuses, 5xx it is down
	if response.StatusCode != http.StatusOK {
		return Answer{}, Unavailable(strconv.Itoa(response.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer+1))
	if err != nil {
		return Answer{}, failure(err)
	}
	if len(body) > maxAnswer {
		return Answer{}, Unavailable("too large")
	}
	return parse(body)
}

// failure names the kind of a failure, and nothing of the request.
func failure(err error) Unavailable {
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return "timeout"
	}
	return "connection"
}

// parse reads {visible: [{id, name}], hidden: n}, ids and names as text whatever they are.
func parse(body []byte) (Answer, error) {
	const garbage = Unavailable("garbage")
	var answer struct {
		Visible *[]map[string]json.RawMessage `json:"visible"`
		Hidden  json.RawMessage               `json:"hidden"`
	}
	if json.Unmarshal(body, &answer) != nil || answer.Visible == nil {
		return Answer{}, garbage
	}
	text := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) == nil && string(raw) != "null" {
			return s
		}
		return string(raw)
	}
	out := Answer{Visible: []Thing{}}
	for _, thing := range *answer.Visible {
		id, name := thing["id"], thing["name"]
		if id == nil || name == nil {
			return Answer{}, garbage
		}
		out.Visible = append(out.Visible, Thing{text(id), text(name)})
	}
	var number float64
	if json.Unmarshal(answer.Hidden, &number) == nil && string(answer.Hidden) != "null" {
		out.Hidden = int64(number)
		return out, nil
	}
	var written string
	if json.Unmarshal(answer.Hidden, &written) != nil {
		return Answer{}, garbage
	}
	n, err := strconv.ParseInt(strings.TrimSpace(written), 10, 64)
	if err != nil {
		return Answer{}, garbage
	}
	out.Hidden = n
	return out, nil
}
