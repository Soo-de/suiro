package apitest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/Soo-de/suiro/internal/api"
)

// backticked matches a code written in backticks in a response description.
var backticked = regexp.MustCompile("`([^`]+)`")

// loadSpec parses api.Spec once per process.
var loadSpec = sync.OnceValues(func() (*openapi3.T, error) {
	return openapi3.NewLoader().LoadFromData(api.Spec)
})

// Check returns an error when the response does not conform to the
// operation's description in api.Spec: a declared status, the declared media
// type, a body that is exactly one JSON value valid against the declared
// schema and, from status 400, a problem body with a declared code.
func Check(operationID string, status int, header http.Header, body []byte) error {
	doc, err := loadSpec()
	if err != nil {
		return fmt.Errorf("load api.Spec: %w", err)
	}
	op := findOperation(doc, operationID)
	if op == nil {
		return fmt.Errorf("operation %q is not in api.Spec", operationID)
	}
	ref := op.Responses.Status(status)
	if ref == nil || ref.Value == nil {
		return fmt.Errorf("%s: status %d is not declared", operationID, status)
	}
	resp := ref.Value

	media, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil {
		return fmt.Errorf("%s %d: Content-Type %q: %w", operationID, status, header.Get("Content-Type"), err)
	}
	content := resp.Content.Get(media)
	if content == nil {
		return fmt.Errorf("%s %d: media type %q is not the declared one", operationID, status, media)
	}

	var value any
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&value); err != nil {
		return fmt.Errorf("%s %d: body is not JSON: %w", operationID, status, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s %d: body has data after the first JSON value", operationID, status)
	}
	if content.Schema != nil {
		if err := content.Schema.Value.VisitJSON(value, openapi3.EnableJSONSchema2020(), openapi3.MultiErrors()); err != nil {
			return fmt.Errorf("%s %d: body does not match the schema: %w", operationID, status, err)
		}
	}

	if status >= 400 {
		return checkProblem(operationID, status, resp, value)
	}
	return nil
}

// CheckResponse calls t.Error with Check's error, if there is one.
func CheckResponse(t testing.TB, operationID string, status int, header http.Header, body []byte) {
	t.Helper()
	if err := Check(operationID, status, header, body); err != nil {
		t.Error(err)
	}
}

func findOperation(doc *openapi3.T, id string) *openapi3.Operation {
	for _, item := range doc.Paths.Map() {
		for _, op := range item.Operations() {
			if op.OperationID == id {
				return op
			}
		}
	}
	return nil
}

// checkProblem checks the fixed parts of an error body and that its code is
// one the response's description lists.
func checkProblem(operationID string, status int, resp *openapi3.Response, value any) error {
	obj, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s %d: error body is not an object", operationID, status)
	}
	if typ, _ := obj["type"].(string); typ != "about:blank" {
		return fmt.Errorf("%s %d: type is %v, want about:blank", operationID, status, obj["type"])
	}
	if title, _ := obj["title"].(string); title != http.StatusText(status) {
		return fmt.Errorf("%s %d: title is %v, want %q", operationID, status, obj["title"], http.StatusText(status))
	}
	if got, _ := obj["status"].(float64); got != float64(status) {
		return fmt.Errorf("%s %d: status field is %v", operationID, status, obj["status"])
	}
	var codes []string
	if resp.Description != nil {
		for _, m := range backticked.FindAllStringSubmatch(*resp.Description, -1) {
			codes = append(codes, m[1])
		}
	}
	code, _ := obj["code"].(string)
	if !slices.Contains(codes, code) {
		return fmt.Errorf("%s %d: code %s is not one of %v", operationID, status, strconv.Quote(code), codes)
	}
	return nil
}
