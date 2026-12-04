package githubapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const (
	redactValue = "test-installation-token-secret"
	redactRepo  = "https://github.com/acme/payments"
)

func redactToken() Token {
	return NewToken(redactValue, redactRepo, time.Date(2026, 3, 1, 13, 0, 0, 0, time.UTC))
}

func TestTokenFormattersOmitValue(t *testing.T) {
	tok := redactToken()
	outputs := map[string]string{
		"%v":          fmt.Sprintf("%v", tok),
		"%+v":         fmt.Sprintf("%+v", tok),
		"%s":          fmt.Sprintf("<%s>", tok),
		"%#v":         fmt.Sprintf("%#v", tok),
		"String":      tok.String(),
		"GoString":    tok.GoString(),
		"pointer %v":  fmt.Sprintf("%v", &tok),
		"pointer %+v": fmt.Sprintf("%+v", &tok),
		"in slice":    fmt.Sprintf("%v", []Token{tok}),
		"in struct":   fmt.Sprintf("%+v", struct{ T Token }{tok}),
	}
	for name, out := range outputs {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(out, redactValue) {
				t.Errorf("output shows the token value: %q", out)
			}
			if !strings.Contains(out, redactRepo) {
				t.Errorf("output lacks the repository: %q", out)
			}
		})
	}
}

func TestTokenStringFormat(t *testing.T) {
	tok := redactToken()
	want := "githubapp.Token{Repository: https://github.com/acme/payments, ExpiresAt: 2026-03-01T13:00:00Z}"
	if got := tok.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	if tok.GoString() != want {
		t.Errorf("GoString() = %q, want %q", tok.GoString(), want)
	}
}

func TestTokenJSON(t *testing.T) {
	tok := redactToken()
	for name, v := range map[string]any{"value": tok, "pointer": &tok, "nested": map[string]any{"t": tok}} {
		t.Run(name, func(t *testing.T) {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), redactValue) {
				t.Errorf("JSON shows the token value: %s", b)
			}
			if !strings.Contains(string(b), redactRepo) {
				t.Errorf("JSON lacks the repository: %s", b)
			}
		})
	}
	b, err := json.Marshal(tok)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["repository"] != redactRepo {
		t.Errorf("JSON = %s, want exactly repository and expires_at", b)
	}
	exp, ok := got["expires_at"].(string)
	if !ok {
		t.Fatalf("expires_at missing or not a string: %s", b)
	}
	if ts, err := time.Parse(time.RFC3339, exp); err != nil || !ts.Equal(tok.ExpiresAt) {
		t.Errorf("expires_at = %q, want %v", exp, tok.ExpiresAt)
	}
}

func TestTokenLogValue(t *testing.T) {
	tok := redactToken()
	if tok.LogValue().Kind() != slog.KindGroup {
		t.Errorf("LogValue kind = %v, want group", tok.LogValue().Kind())
	}
	for name, mk := range map[string]func(*bytes.Buffer) slog.Handler{
		"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
		"json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			slog.New(mk(&buf)).Info("minted", slog.Any("token", tok))
			out := buf.String()
			if strings.Contains(out, redactValue) {
				t.Errorf("log shows the token value: %s", out)
			}
			if !strings.Contains(out, redactRepo) {
				t.Errorf("log lacks the repository: %s", out)
			}
			if !strings.Contains(out, "expires_at") {
				t.Errorf("log lacks expires_at: %s", out)
			}
		})
	}
}

type fakeHolderExported struct {
	Name  string
	Token Token
}

type fakeHolderUnexported struct {
	Name  string
	token Token
}

func TestTokenNestedInStructsOmitsValue(t *testing.T) {
	tok := redactToken()
	holders := map[string]any{
		"exported":           fakeHolderExported{"x", tok},
		"exported pointer":   &fakeHolderExported{"x", tok},
		"unexported":         fakeHolderUnexported{"x", tok},
		"unexported pointer": &fakeHolderUnexported{"x", tok},
	}
	for name, h := range holders {
		t.Run(name, func(t *testing.T) {
			outputs := map[string]string{
				"%v":  fmt.Sprintf("%v", h),
				"%+v": fmt.Sprintf("%+v", h),
				"%#v": fmt.Sprintf("%#v", h),
			}
			b, err := json.Marshal(h)
			if err != nil {
				t.Fatal(err)
			}
			outputs["json"] = string(b)
			for hn, mk := range map[string]func(*bytes.Buffer) slog.Handler{
				"slog text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
				"slog json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
			} {
				var buf bytes.Buffer
				slog.New(mk(&buf)).Info("holder", slog.Any("holder", h))
				outputs[hn] = buf.String()
			}
			for form, out := range outputs {
				if strings.Contains(out, redactValue) {
					t.Errorf("%s shows the token value: %s", form, out)
				}
			}
		})
	}
}

// fakeFormat hides the verb from vet, which rejects %d on a type with String.
func fakeFormat(verb string, v any) string { return fmt.Sprintf(verb, v) }

func TestTokenDecimalVerbOmitsValue(t *testing.T) {
	tok := redactToken()
	asBytes := fakeFormat("%d", []byte(redactValue))
	for _, out := range []string{fakeFormat("%d", tok), fakeFormat("%d", &tok), fakeFormat("%d", []Token{tok})} {
		if strings.Contains(out, redactValue) || strings.Contains(out, asBytes) {
			t.Errorf("%%d shows the token value: %q", out)
		}
	}
}

func TestMintedTokenFormattersOmitValue(t *testing.T) {
	env := newFakeEnv(t)
	tok := mustToken(t, env, fakeRepo, fakeReadContents)
	b, err := json.Marshal(tok)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{fmt.Sprintf("%v", tok), fmt.Sprintf("%#v", tok), string(b)} {
		if strings.Contains(out, tok.Value()) {
			t.Errorf("output shows the minted value: %q", out)
		}
	}
}

func TestTokenNestedEveryVerbOmitsValue(t *testing.T) {
	tok := redactToken()
	var byValueExported any = fakeHolderExported{"x", tok}
	var byPointerExported any = &fakeHolderExported{"x", tok}
	var byValueUnexported any = fakeHolderUnexported{"x", tok}
	var byPointerUnexported any = &fakeHolderUnexported{"x", tok}
	holders := map[string]any{
		"exported":           byValueExported,
		"exported pointer":   byPointerExported,
		"unexported":         byValueUnexported,
		"unexported pointer": byPointerUnexported,
	}
	hexValue := fmt.Sprintf("%x", []byte(redactValue))
	decValue := fakeFormat("%d", []byte(redactValue))
	for name, h := range holders {
		t.Run(name, func(t *testing.T) {
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
				out := fakeFormat(verb, h)
				for _, secret := range []string{redactValue, hexValue, decValue, fmt.Sprintf("%q", redactValue)} {
					if strings.Contains(out, secret) {
						t.Errorf("%s shows the token value (%q): %s", verb, secret, out)
					}
				}
			}
			err := fmt.Errorf("holder: %s", h)
			if strings.Contains(err.Error(), redactValue) || strings.Contains(err.Error(), hexValue) {
				t.Errorf("wrapped error shows the token value: %s", err)
			}
		})
	}
}
