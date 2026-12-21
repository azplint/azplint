package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// client asks a pipeline of the organization for previews of runs.
type client struct {
	http  *http.Client
	url   string // of the pipeline's previews
	token string
	wait  func(time.Duration) // before trying again; tests replace it
}

type previewRequest struct {
	PreviewRun         bool              `json:"previewRun"`
	Resources          previewResources  `json:"resources"`
	TemplateParameters map[string]string `json:"templateParameters,omitempty"`
	// YamlOverride is the pipeline's file, in place of the one at the ref.
	YamlOverride *string `json:"yamlOverride,omitempty"`
}

type previewResources struct {
	Repositories map[string]repoRef `json:"repositories"`
}

type repoRef struct {
	RefName string `json:"refName"`
}

// serverError is the server's answer that the pipeline isn't valid: a result
// of a case, not a failure.
type serverError struct {
	Message string `json:"message"`
	TypeKey string `json:"typeKey"`
}

func (e *serverError) Error() string { return e.TypeKey + ": " + e.Message }

// notReadError is the server's failure to read a repository: of the setup,
// such as GitHub's rate limit, and never a result.
type notReadError struct{ msg string }

func (e *notReadError) Error() string {
	return "the server couldn't read the repository, which isn't a result (GitHub's rate limit?): " + e.msg
}

// preview returns the pipeline as the server expands it, or a *serverError.
func (c *client) preview(req previewRequest) (string, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	for attempt := 0; ; attempt++ {
		r, err := http.NewRequest(http.MethodPost, c.url, bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		r.SetBasicAuth("", c.token)
		r.Header.Set("Content-Type", "application/json")
		resp, err := c.http.Do(r)
		if err != nil {
			if attempt < 3 {
				c.wait(time.Duration(attempt+1) * 2 * time.Second)
				continue
			}
			return "", err
		}
		data, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return "", err
		}
		switch {
		case resp.StatusCode == http.StatusOK:
			var out struct {
				FinalYaml string `json:"finalYaml"`
			}
			if err := json.Unmarshal(data, &out); err != nil {
				return "", fmt.Errorf("the answer: %w", err)
			}
			return out.FinalYaml, nil
		case resp.StatusCode == http.StatusBadRequest:
			var se serverError
			if err := json.Unmarshal(data, &se); err != nil || se.Message == "" {
				return "", fmt.Errorf("the server answered 400: %s", cut(data))
			}
			if !strings.Contains(se.Message, "Unable to resolve the reference") {
				return "", &se
			}
			if attempt < 3 {
				c.wait(time.Duration(attempt+1) * 3 * time.Second)
				continue
			}
			return "", &notReadError{se.Message}
		case (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < 5:
			wait := time.Duration(attempt+1) * 5 * time.Second
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
				wait = time.Duration(s) * time.Second
			}
			c.wait(wait)
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
			resp.StatusCode == http.StatusNonAuthoritativeInfo: // a page to sign in
			return "", fmt.Errorf("the server answered %d: the token needs Build (Read & execute) and Code (Read & write)", resp.StatusCode)
		default:
			return "", fmt.Errorf("the server answered %d: %s", resp.StatusCode, cut(data))
		}
	}
}

// cut is data, cut short for a message.
func cut(data []byte) string {
	const n = 500
	if len(data) > n {
		return string(data[:n]) + "…"
	}
	return string(data)
}

// errStopped is a case not asked about: the server kept failing to read.
var errStopped = errors.New("not asked: the server kept failing to read the repository")

// breaker stops the requests after a run of failures to read, so that a
// rate limit isn't made longer.
type breaker struct {
	mu      sync.Mutex
	streak  int
	tripped bool
}

func (b *breaker) open() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tripped
}

func (b *breaker) record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := errors.AsType[*notReadError](err); !ok {
		b.streak = 0
		return
	}
	b.streak++
	if b.streak >= 5 {
		b.tripped = true
	}
}
