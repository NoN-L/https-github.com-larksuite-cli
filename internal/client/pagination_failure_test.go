// Copyright (c) 2026 Lark Technologies Pte. Ltd.
// SPDX-License-Identifier: MIT

package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/larksuite/cli/errs"
	"github.com/larksuite/cli/internal/core"
)

// pageSeqTransport replays responders in order, one per request. It lets a test
// make page 1 succeed and page 2 fail, which is the shape this file is about.
func pageSeqTransport(responders ...func() (*http.Response, error)) http.RoundTripper {
	i := 0
	return roundTripFunc(func(*http.Request) (*http.Response, error) {
		if i >= len(responders) {
			return nil, errors.New("unexpected extra request")
		}
		r := responders[i]
		i++
		return r()
	})
}

// firstPageHasMore is a successful page 1 that advertises a next page, so the
// loop is guaranteed to attempt page 2.
func firstPageHasMore() (*http.Response, error) {
	return jsonResponse(map[string]interface{}{
		"code": 0, "msg": "ok",
		"data": map[string]interface{}{
			"items":      []interface{}{map[string]interface{}{"id": "first"}},
			"has_more":   true,
			"page_token": "tok-2",
		},
	}), nil
}

// errSimulatedTransport is a stable sentinel so the tests can assert the
// transport error is carried through the pagination loop rather than merely
// classified as a network failure — the loop must not swallow the cause.
var errSimulatedTransport = errors.New("simulated transport failure")

func transportFailure() (*http.Response, error) {
	return nil, errSimulatedTransport
}

func TestPaginateAll_LaterPageTransportErrorPropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(firstPageHasMore, transportFailure))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET",
		URL:    "/open-apis/test",
		As:     "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want transport error from page 2")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryNetwork {
		t.Errorf("errs.CategoryOf(err) = %q, want %q", got, errs.CategoryNetwork)
	}
	if !errors.Is(err, errSimulatedTransport) {
		t.Errorf("errors.Is(err, errSimulatedTransport) = false; cause was not preserved; err = %v", err)
	}
}

func TestStreamPages_LaterPageTransportErrorPropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(firstPageHasMore, transportFailure))

	_, _, err := ac.StreamPages(context.Background(), RawApiRequest{
		Method: "GET",
		URL:    "/open-apis/test",
		As:     "bot",
	}, func([]interface{}) error { return nil },
		PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("StreamPages() error = nil, want transport error from page 2")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryNetwork {
		t.Errorf("errs.CategoryOf(err) = %q, want %q", got, errs.CategoryNetwork)
	}
	if !errors.Is(err, errSimulatedTransport) {
		t.Errorf("errors.Is(err, errSimulatedTransport) = false; cause was not preserved; err = %v", err)
	}
}

// businessFailure builds a page that failed with a non-zero business code.
// Such a page carries no data object, which is why the merged view used to
// report has_more=false and hide the failure.
func businessFailure(code int, msg string) func() (*http.Response, error) {
	return func() (*http.Response, error) {
		return jsonResponse(map[string]interface{}{"code": code, "msg": msg}), nil
	}
}

// Unknown codes fall through errclass's codemeta table into CategoryAPI.
func TestPaginateAll_LaterPageUnknownBusinessCodePropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, businessFailure(999999, "fixture unknown error")))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET",
		URL:    "/open-apis/test",
		As:     "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want business error from page 2")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryAPI {
		t.Errorf("errs.CategoryOf(err) = %q, want %q", got, errs.CategoryAPI)
	}

	p, ok := errs.ProblemOf(err)
	if !ok {
		t.Fatalf("errs.ProblemOf(err) = _, false; want a typed problem; err = %T: %v", err, err)
	}
	if p.Subtype != errs.SubtypeUnknown {
		t.Errorf("subtype = %q, want %q", p.Subtype, errs.SubtypeUnknown)
	}
}

// 230027 is in the codemeta table, so it classifies as authorization.
//
// The point of this case is the comparison in its name, so it runs both pages
// rather than asserting a hardcoded pair and calling that "matches page 1".
// Page 1 reaches its classification through the command layer: the loop hands
// back (failing page, nil) and CheckResponse turns it into the typed error.
// A later page is classified inside the loop. Both must land on the same
// category and subtype, or --page-all would report the same API failure
// differently depending on which page it arrived on.
func TestPaginateAll_LaterPageKnownBusinessCodeMatchesPageOneClassification(t *testing.T) {
	const code, msg = 230027, "user not authorized"
	opts := PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"}
	req := RawApiRequest{Method: "GET", URL: "/open-apis/test", As: "bot"}

	laterAC, _ := newTestAPIClient(t, pageSeqTransport(firstPageHasMore, businessFailure(code, msg)))
	_, laterErr := laterAC.PaginateAll(context.Background(), req, opts)
	if laterErr == nil {
		t.Fatal("PaginateAll() error = nil, want business error from page 2")
	}

	firstAC, _ := newTestAPIClient(t, pageSeqTransport(businessFailure(code, msg)))
	firstResult, err := firstAC.PaginateAll(context.Background(), req, opts)
	if err != nil {
		t.Fatalf("PaginateAll() on a failing page 1 = %v, want nil so the command layer can dump the raw response", err)
	}
	firstErr := firstAC.CheckResponse(firstResult, opts.Identity)
	if firstErr == nil {
		t.Fatal("CheckResponse() on a failing page 1 = nil, want the typed error the command layer reports")
	}

	if got, want := errs.CategoryOf(laterErr), errs.CategoryOf(firstErr); got != want {
		t.Errorf("category: later page = %q, page 1 = %q; want identical", got, want)
	}
	if got := errs.CategoryOf(laterErr); got != errs.CategoryAuthorization {
		t.Errorf("errs.CategoryOf(laterErr) = %q, want %q", got, errs.CategoryAuthorization)
	}

	laterP, ok := errs.ProblemOf(laterErr)
	if !ok {
		t.Fatalf("errs.ProblemOf(laterErr) = _, false; want a typed problem; err = %T: %v", laterErr, laterErr)
	}
	firstP, ok := errs.ProblemOf(firstErr)
	if !ok {
		t.Fatalf("errs.ProblemOf(firstErr) = _, false; want a typed problem; err = %T: %v", firstErr, firstErr)
	}
	if laterP.Subtype != firstP.Subtype {
		t.Errorf("subtype: later page = %q, page 1 = %q; want identical", laterP.Subtype, firstP.Subtype)
	}
	if laterP.Subtype != errs.SubtypeUserUnauthorized {
		t.Errorf("subtype = %q, want %q", laterP.Subtype, errs.SubtypeUserUnauthorized)
	}
}

// The streaming path already surfaced non-zero codes before this change (the
// failing page was appended and returned as the last result, where the command
// layer's CheckResponse caught it). This case locks that behaviour against
// regression now that the error is built inside the loop instead.
//
// The "[pagination] streamed N pages" summary has its own case below; this one
// stays scoped to the error the caller receives.
func TestStreamPages_LaterPageKnownBusinessCodePropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, businessFailure(230027, "user not authorized")))

	_, _, err := ac.StreamPages(context.Background(), RawApiRequest{
		Method: "GET",
		URL:    "/open-apis/test",
		As:     "bot",
	}, func([]interface{}) error { return nil },
		PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("StreamPages() error = nil, want business error from page 2")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryAuthorization {
		t.Errorf("errs.CategoryOf(err) = %q, want %q", got, errs.CategoryAuthorization)
	}
}

// statusResponse builds a page with an explicit HTTP status and a raw body,
// which jsonResponse cannot express (it hardcodes 200 and marshals a value).
func statusResponse(status int, body string) func() (*http.Response, error) {
	return func() (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
}

// A gateway 5xx carries no business code, so the code!=0 branch never fires and
// the page used to be appended as a success. HandleResponse already classifies
// this shape by status; the pagination path must not be the one place that
// swallows it.
func TestPaginateAll_LaterPageHTTPErrorWithoutBusinessCodePropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, statusResponse(502, `{"msg":"Bad Gateway"}`)))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want HTTP 502 from page 2")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryNetwork {
		t.Errorf("errs.CategoryOf(err) = %q, want %q", got, errs.CategoryNetwork)
	}
}

// A 200 whose body is JSON null leaves result == nil, so the map assertion that
// guards the code check fails and the loop breaks with pageToken empty.
func TestPaginateAll_LaterPageNullBodyPropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, statusResponse(200, `null`)))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want failure for an uninterpretable page 2")
	}
	// Asserting the subtype, not just that something failed: a bare error would
	// satisfy the check above while exiting under a different code than the
	// invalid-response contract this branch promises.
	p, ok := errs.ProblemOf(err)
	if !ok {
		t.Fatalf("errs.ProblemOf(err) = _, false; want a typed problem; err = %T: %v", err, err)
	}
	if p.Subtype != errs.SubtypeInvalidResponse {
		t.Errorf("subtype = %q, want %q", p.Subtype, errs.SubtypeInvalidResponse)
	}
}

// Page 1 promised more data; a later page with no code field cannot be read as
// a valid continuation, so reporting the run as complete is the same lie #2477
// is about.
func TestPaginateAll_LaterPageObjectWithoutCodePropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, statusResponse(200, `{"data":{"items":[]}}`)))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want failure for a page 2 carrying no code")
	}
	p, ok := errs.ProblemOf(err)
	if !ok {
		t.Fatalf("errs.ProblemOf(err) = _, false; want a typed problem; err = %T: %v", err, err)
	}
	if p.Subtype != errs.SubtypeInvalidResponse {
		t.Errorf("subtype = %q, want %q", p.Subtype, errs.SubtypeInvalidResponse)
	}
}

// Ordering guard: a response that carries BOTH a 4xx status and a non-zero
// business code must still classify by the code, the way HandleResponse does
// (check() runs before the status branch). Classifying by status here would
// downgrade 230027 from authorization to a generic HTTP error and, on page 1,
// would skip the raw-response dump the command layer owns.
func TestPaginateAll_LaterPageBusinessCodeWinsOverHTTPStatus(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, statusResponse(403, `{"code":230027,"msg":"user not authorized"}`)))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want business error from page 2")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryAuthorization {
		t.Errorf("errs.CategoryOf(err) = %q, want %q (status must not preempt the business code)",
			got, errs.CategoryAuthorization)
	}
}

// Without --page-all the same 502 is an error via HandleResponse. The paginated
// path must agree, or one command reports two different exit codes for one
// response depending on a flag.
func TestPaginateAll_FirstPageHTTPErrorPropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(statusResponse(502, `{"msg":"Bad Gateway"}`)))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want HTTP 502 from page 1")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryNetwork {
		t.Errorf("errs.CategoryOf(err) = %q, want %q", got, errs.CategoryNetwork)
	}
}

func TestStreamPages_LaterPageHTTPErrorWithoutBusinessCodePropagates(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, statusResponse(502, `{"msg":"Bad Gateway"}`)))

	_, _, err := ac.StreamPages(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, func([]interface{}) error { return nil },
		PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("StreamPages() error = nil, want HTTP 502 from page 2")
	}
	if got := errs.CategoryOf(err); got != errs.CategoryNetwork {
		t.Errorf("errs.CategoryOf(err) = %q, want %q", got, errs.CategoryNetwork)
	}
}

// The [page N] progress lines are the only place the loop treats page 1 and a
// later page differently on the failure path, and paginateLoop's comment names
// that guard specifically. It has to be asserted here, on the client's own
// ErrOut: the cmd-layer harnesses point ac.ErrOut at io.Discard, so the errOut
// assertions there check the command's output and can never fail on this.
func TestPaginateAll_StoppingLineIsLaterPagesOnly(t *testing.T) {
	req := RawApiRequest{Method: "GET", URL: "/open-apis/test", As: "bot"}
	opts := PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"}

	t.Run("later page reports why it stopped", func(t *testing.T) {
		ac, errBuf := newTestAPIClient(t, pageSeqTransport(firstPageHasMore, transportFailure))
		if _, err := ac.PaginateAll(context.Background(), req, opts); err == nil {
			t.Fatal("PaginateAll() error = nil, want transport error from page 2")
		}
		if want := "[page 2] error, stopping pagination"; !strings.Contains(errBuf.String(), want) {
			t.Errorf("ErrOut = %q, want it to contain %q", errBuf.String(), want)
		}
	})

	t.Run("page 1 does not, having stopped nothing", func(t *testing.T) {
		ac, errBuf := newTestAPIClient(t, pageSeqTransport(transportFailure))
		if _, err := ac.PaginateAll(context.Background(), req, opts); err == nil {
			t.Fatal("PaginateAll() error = nil, want transport error from page 1")
		}
		if strings.Contains(errBuf.String(), "stopping pagination") {
			t.Errorf("ErrOut = %q, want no \"stopping pagination\" line for a page-1 failure", errBuf.String())
		}
	})
}

// Streaming formats leave the successful pages on stdout, so the run's extent
// is information the caller cannot recover from the exit code alone.
func TestStreamPages_FailureReportsHowMuchWasStreamed(t *testing.T) {
	ac, errBuf := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, businessFailure(230027, "user not authorized")))

	var streamed []interface{}
	_, _, err := ac.StreamPages(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, func(items []interface{}) error {
		streamed = append(streamed, items...)
		return nil
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("StreamPages() error = nil, want business error from page 2")
	}
	// The counts in the summary line are only meaningful if the items really
	// reached the caller, so assert the emission itself rather than trusting
	// the line to describe it.
	if len(streamed) != 1 {
		t.Fatalf("onItems received %d items, want the single page-1 item; got %#v", len(streamed), streamed)
	}
	if item, ok := streamed[0].(map[string]interface{}); !ok || item["id"] != "first" {
		t.Errorf("streamed item = %#v, want the page-1 item {id: first}", streamed[0])
	}
	want := "[pagination] streamed 1 pages, 1 total items before the run failed"
	if !strings.Contains(errBuf.String(), want) {
		t.Errorf("ErrOut = %q, want it to contain %q", errBuf.String(), want)
	}
}

// util.ToFloat64 returns (0, false) for anything that is not a number, and the
// loop reads only the value — so a code that is present but undecodable looks
// exactly like code 0. Checking the key's presence is not enough.
func TestPaginateAll_LaterPageUndecodableCodePropagates(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"null code", `{"code":null,"msg":"gateway error"}`},
		{"string code", `{"code":"230027","msg":"user not authorized"}`},
		{"object code", `{"code":{},"msg":"nonsense"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ac, _ := newTestAPIClient(t, pageSeqTransport(
				firstPageHasMore, statusResponse(200, tc.body)))

			_, err := ac.PaginateAll(context.Background(), RawApiRequest{
				Method: "GET", URL: "/open-apis/test", As: "bot",
			}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

			if err == nil {
				t.Fatal("PaginateAll() error = nil, want failure for an undecodable code")
			}
			p, ok := errs.ProblemOf(err)
			if !ok {
				t.Fatalf("errs.ProblemOf(err) = _, false; want a typed problem; err = %T: %v", err, err)
			}
			if p.Subtype != errs.SubtypeInvalidResponse {
				t.Errorf("subtype = %q, want %q", p.Subtype, errs.SubtypeInvalidResponse)
			}
		})
	}
}

// A body that claims to be JSON is decoded by the SDK inside DoAPI, which fails
// there and returns no response — so these never reach callPage's parse branch
// and stay internal errors. Only a body whose Content-Type is not JSON gets that
// far with its status intact; that case is covered by
// TestPaginateAll_LaterPageNonJSONErrorIsClassifiedByStatus, and the two
// together are what separate the paths.
//
// The Content-Type is the whole distinction, so both fixtures here declare
// application/json deliberately.
func TestPaginateAll_UnparseableJSONLaterPageFailsInsideDoAPI(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"truncated JSON on 200", 200, `{"code":0,`},
		{"HTML on 502", 502, `<html>Bad Gateway</html>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ac, _ := newTestAPIClient(t, pageSeqTransport(
				firstPageHasMore, statusResponse(tc.status, tc.body)))

			_, err := ac.PaginateAll(context.Background(), RawApiRequest{
				Method: "GET", URL: "/open-apis/test", As: "bot",
			}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

			if err == nil {
				t.Fatal("PaginateAll() error = nil, want an unparseable page 2 to fail")
			}
			p, ok := errs.ProblemOf(err)
			if !ok {
				t.Fatalf("errs.ProblemOf(err) = _, false; want a typed problem; err = %T: %v", err, err)
			}
			if p.Subtype != errs.SubtypeInvalidResponse {
				t.Errorf("subtype = %q, want %q", p.Subtype, errs.SubtypeInvalidResponse)
			}
		})
	}
}

// ctResponse builds a page with an explicit Content-Type. statusResponse always
// says application/json, and that difference is load-bearing: the SDK decodes a
// body only when it claims to be JSON, so the Content-Type decides whether an
// unparseable page fails inside DoAPI or reaches callPage with its status still
// readable. A fixture that only ever says application/json cannot see the
// difference — which is how the misclassification below went unnoticed.
func ctResponse(status int, contentType, body string) func() (*http.Response, error) {
	return func() (*http.Response, error) {
		h := http.Header{}
		if contentType != "" {
			h.Set("Content-Type", contentType)
		}
		return &http.Response{
			StatusCode: status,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
}

// A gateway 5xx is served as text/html far more often than as JSON. The SDK
// leaves such a body alone, so it arrives at callPage with the status intact and
// must be classified by it: HandleResponse does exactly that for the same
// response (response.go), and reporting an internal decode failure here would
// exit 5 where plain `api` exits 4.
func TestPaginateAll_LaterPageNonJSONErrorIsClassifiedByStatus(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		body        string
		wantCat     errs.Category
	}{
		{"502 text/html", 502, "text/html", `<html>Bad Gateway</html>`, errs.CategoryNetwork},
		{"502 text/plain", 502, "text/plain", `Bad Gateway`, errs.CategoryNetwork},
		{"502 with no content-type", 502, "", `<html>Bad Gateway</html>`, errs.CategoryNetwork},
		{"404 text/html", 404, "text/html", `<html>Not Found</html>`, errs.CategoryAPI},
		// 504 is deliberately absent: the SDK maps it to a server timeout inside
		// DoAPI, so it never reaches this branch and a case for it would pass
		// whether or not the branch exists.
	} {
		t.Run(tc.name, func(t *testing.T) {
			ac, _ := newTestAPIClient(t, pageSeqTransport(
				firstPageHasMore, ctResponse(tc.status, tc.contentType, tc.body)))

			_, err := ac.PaginateAll(context.Background(), RawApiRequest{
				Method: "GET", URL: "/open-apis/test", As: "bot",
			}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

			if err == nil {
				t.Fatalf("PaginateAll() error = nil, want HTTP %d from page 2", tc.status)
			}
			if got := errs.CategoryOf(err); got != tc.wantCat {
				t.Errorf("errs.CategoryOf(err) = %q, want %q (status must classify a non-JSON error page)",
					got, tc.wantCat)
			}
		})
	}
}

// The counterpart: when the body claims to be JSON the SDK decodes it inside
// DoAPI and fails there, with no response left to read a status from. Both
// paths report an internal error, so the two agree; this pins which one runs.
func TestPaginateAll_LaterPageJSONContentTypeFailsInsideDoAPI(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, ctResponse(502, "application/json", `<html>Bad Gateway</html>`)))

	_, err := ac.PaginateAll(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("PaginateAll() error = nil, want a decode failure from page 2")
	}
	p, ok := errs.ProblemOf(err)
	if !ok {
		t.Fatalf("errs.ProblemOf(err) = _, false; want a typed problem; err = %T: %v", err, err)
	}
	if p.Subtype != errs.SubtypeInvalidResponse {
		t.Errorf("subtype = %q, want %q", p.Subtype, errs.SubtypeInvalidResponse)
	}
}

// onItems is what writes a page out, and it can refuse — a safety scan or a
// failing writer. Items it rejected never reached stdout, so counting them
// would make the failure summary overstate the run in exactly the case the
// caller is reading it for.
func TestStreamPages_FailureCountExcludesRejectedItems(t *testing.T) {
	ac, errBuf := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore,
		func() (*http.Response, error) {
			return jsonResponse(map[string]interface{}{
				"code": 0, "msg": "ok",
				"data": map[string]interface{}{
					"items": []interface{}{
						map[string]interface{}{"id": "a"}, map[string]interface{}{"id": "b"},
						map[string]interface{}{"id": "c"}, map[string]interface{}{"id": "d"},
						map[string]interface{}{"id": "e"},
					},
					"has_more": false,
				},
			}), nil
		}))

	errWriterRefused := errors.New("writer refused the page")
	page := 0
	_, _, err := ac.StreamPages(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, func([]interface{}) error {
		page++
		if page == 2 {
			return errWriterRefused
		}
		return nil
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if !errors.Is(err, errWriterRefused) {
		t.Fatalf("StreamPages() error = %v, want the callback's error", err)
	}
	want := "[pagination] streamed 1 pages, 1 total items before the run failed"
	if !strings.Contains(errBuf.String(), want) {
		t.Errorf("ErrOut = %q, want it to contain %q — the 5 rejected items must not be counted",
			errBuf.String(), want)
	}
}

// A page whose data carries no array field is fetched and accumulated, but the
// streaming callback returns before onItems ever sees it — nothing from it
// reaches stdout. The failure summary answers "how much of my output is real",
// so counting that page would answer it with a page that produced none.
//
// len(results) is 2 here and the emitted count is 1; a test that could not tell
// them apart would not be testing anything.
func TestStreamPages_FailureCountExcludesPagesThatEmittedNothing(t *testing.T) {
	pageWithoutArray := func() (*http.Response, error) {
		return jsonResponse(map[string]interface{}{
			"code": 0, "msg": "ok",
			"data": map[string]interface{}{"has_more": true, "page_token": "tok-3"},
		}), nil
	}

	ac, errBuf := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore,
		pageWithoutArray,
		businessFailure(230027, "user not authorized"),
	))

	var streamed []interface{}
	_, _, err := ac.StreamPages(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: "bot",
	}, func(items []interface{}) error {
		streamed = append(streamed, items...)
		return nil
	}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

	if err == nil {
		t.Fatal("StreamPages() error = nil, want business error from page 3")
	}
	if len(streamed) != 1 {
		t.Fatalf("onItems received %d items, want only page 1's; got %#v", len(streamed), streamed)
	}
	want := "[pagination] streamed 1 pages, 1 total items before the run failed"
	if !strings.Contains(errBuf.String(), want) {
		t.Errorf("ErrOut = %q, want it to contain %q — page 2 emitted nothing and must not be counted",
			errBuf.String(), want)
	}
}

// The classification a later page's failure gets must match the identity the
// request was actually sent with. An empty opts.Identity is not neutral:
// errclass rewrites it to "user" and the bot then receives the user-facing
// recovery text instead of the app-console scope guidance it needs.
//
// The command entry points happen to fill Identity today, so this asserts the
// contract at the layer that owns CheckResponse rather than at the layer that
// currently happens to protect it.
func TestPaginateAll_LaterPageErrorKeepsRequestIdentityWhenOptsOmitsIt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		optsID    core.Identity
		requestAs core.Identity
		want      core.Identity
	}{
		{"opts empty falls back to the request", "", core.AsBot, core.AsBot},
		{"opts auto is treated as unresolved", core.AsAuto, core.AsBot, core.AsBot},
		{"opts wins when it is a real identity", core.AsUser, core.AsBot, core.AsUser},
		{"both unset lands on user", "", "", core.AsUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ac, _ := newTestAPIClient(t, pageSeqTransport(
				firstPageHasMore, businessFailure(230027, "user not authorized")))

			_, err := ac.PaginateAll(context.Background(), RawApiRequest{
				Method: "GET", URL: "/open-apis/test", As: tc.requestAs,
			}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: tc.optsID})

			if err == nil {
				t.Fatal("PaginateAll() error = nil, want business error from page 2")
			}
			var perm *errs.PermissionError
			if !errors.As(err, &perm) {
				t.Fatalf("error is %T, want *errs.PermissionError; err = %v", err, err)
			}
			if core.Identity(perm.Identity) != tc.want {
				t.Errorf("PermissionError.Identity = %q, want %q", perm.Identity, tc.want)
			}
		})
	}
}

func TestStreamPages_LaterPageErrorKeepsRequestIdentityWhenOptsOmitsIt(t *testing.T) {
	ac, _ := newTestAPIClient(t, pageSeqTransport(
		firstPageHasMore, businessFailure(230027, "user not authorized")))

	_, _, err := ac.StreamPages(context.Background(), RawApiRequest{
		Method: "GET", URL: "/open-apis/test", As: core.AsBot,
	}, func([]interface{}) error { return nil },
		PaginationOptions{PageLimit: 0, PageDelay: -1})

	if err == nil {
		t.Fatal("StreamPages() error = nil, want business error from page 2")
	}
	var perm *errs.PermissionError
	if !errors.As(err, &perm) {
		t.Fatalf("error is %T, want *errs.PermissionError; err = %v", err, err)
	}
	if core.Identity(perm.Identity) != core.AsBot {
		t.Errorf("PermissionError.Identity = %q, want %q", perm.Identity, core.AsBot)
	}
}

// An HTTP error whose body still says code 0 is the combination that slips past
// both of the other guards: the business-code block reads success and falls
// through, and the page is a readable object with a usable code, so only the
// status branch can catch it.
func TestPaginateAll_LaterPageHTTPErrorWithZeroCodeIsStillAFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		wantCat errs.Category
	}{
		{"500 with code 0", 500, errs.CategoryNetwork},
		{"404 with code 0", 404, errs.CategoryAPI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ac, _ := newTestAPIClient(t, pageSeqTransport(
				firstPageHasMore, statusResponse(tc.status, `{"code":0,"msg":"ok"}`)))

			_, err := ac.PaginateAll(context.Background(), RawApiRequest{
				Method: "GET", URL: "/open-apis/test", As: "bot",
			}, PaginationOptions{PageLimit: 0, PageDelay: -1, Identity: "bot"})

			if err == nil {
				t.Fatalf("PaginateAll() error = nil, want HTTP %d from page 2 despite code 0", tc.status)
			}
			if got := errs.CategoryOf(err); got != tc.wantCat {
				t.Errorf("errs.CategoryOf(err) = %q, want %q", got, tc.wantCat)
			}
		})
	}
}
