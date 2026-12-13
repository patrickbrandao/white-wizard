// Package typesafe is the TypeSafe AI driver (api.typesafe.ai; ADR 0078,
// spec 006 16.8): POST /v1/systemone, where the Jev models answer typed
// questions (noul, choice, score, box) about a state in one JSON body, and
// GET /v1/models. The API generates no text and never streams: the driver
// invents the answers (probabilities, confidence, box edges) from the
// request, and the engine still applies latency, errors, limits, chaos and
// scenarios around it.
//
// What is marked "observed" was conferred against the real API on
// 2026-12-12 without a key (401, 403, 404, 405, 415, the 422 of a broken
// JSON, the request id header, the redirect of a trailing slash). The
// success bodies follow the OpenAPI document of the real API (embedded,
// openapi.json) and the examples of docs.typesafe.ai; what needs a key
// stays "not conferred" (spec 006, "Não conferidos no real").
package typesafe

import (
	_ "embed"
	"strconv"
	"strings"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

func init() {
	driver.Register("typesafe", func(map[string]string) (driver.Driver, error) { return &Driver{}, nil })
}

// Driver implements driver.Driver for the TypeSafe API.
type Driver struct{}

var (
	_ driver.Driver         = (*Driver)(nil)
	_ driver.Conventioner   = (*Driver)(nil)
	_ driver.Declarer       = (*Driver)(nil)
	_ driver.EngineDeclarer = (*Driver)(nil)
	_ driver.PublicRouter   = (*Driver)(nil)
	_ driver.RouteMisser    = (*Driver)(nil)
	_ driver.IDMinter       = (*Driver)(nil)
)

// openAPI is the document the real API serves at /openapi.json (fetched on
// 2026-12-12, version 0.2.0).
//
//go:embed openapi.json
var openAPI []byte

// Paths the driver serves.
const (
	pathSystemOne = "/v1/systemone"
	pathModels    = "/v1/models"
	pathHealth    = "/health"
	pathOpenAPI   = "/openapi.json"
)

// requestIDHeader carries the request id on every answer but /health
// (observed).
const requestIDHeader = "x-typesafe-request-id"

func (d *Driver) Name() string     { return "typesafe" }
func (d *Driver) Protocol() string { return "typesafe" }

// Routes: the two routes of the API, the health check and the OpenAPI
// document. There is no GET /v1/models/{id} (observed: 404).
func (d *Driver) Routes() []driver.Route {
	return []driver.Route{
		{Method: "POST", Path: pathSystemOne, Kind: driver.KindSystemOne},
		{Method: "GET", Path: pathModels, Kind: driver.KindModels},
		{Method: "GET", Path: pathHealth, Kind: driver.KindResource},
		{Method: "GET", Path: pathOpenAPI, Kind: driver.KindResource},
	}
}

// PublicRoute: /health and /openapi.json answer without a key (observed).
func (d *Driver) PublicRoute(r driver.Route) bool { return r.Kind == driver.KindResource }

// Credential schemes.
const (
	schemeBearer = "bearer"
	schemeNone   = "none"
)

// credentialOf reads Authorization: Bearer <key>. The scheme is matched
// without case and an empty token is no key (observed: "bearer x" is a
// 401, "Bearer " and "Basic x" are the 403 of a missing key).
func credentialOf(h driver.Headers) driver.Credential {
	auth := h.Get("authorization")
	if len(auth) > 7 && strings.EqualFold(auth[:7], "bearer ") {
		if k := strings.TrimSpace(auth[7:]); k != "" {
			return driver.Credential{Key: k, Scheme: schemeBearer}
		}
	}
	return driver.Credential{Scheme: schemeNone}
}

func (d *Driver) Authenticate(h driver.Headers) driver.Credential { return credentialOf(h) }

// Sniff: the credential is a bearer like OpenAI's, so on a path shared at
// the root only the API's own headers or an SDK's User-Agent tell the
// dialect. /v1/systemone is TypeSafe's alone.
func (d *Driver) Sniff(h driver.Headers) bool {
	return h.Get("typesafe-danger-zone-images") != "" || h.Get("typesafe-danger-zone-long-context") != "" ||
		strings.Contains(strings.ToLower(h.Get("user-agent")), "typesafe")
}

// Conventions: x-typesafe-request-id; the key before the body's contents
// (observed; the encoding and the JSON syntax still come first,
// ExtraBeforeAuth); model is the versioned id that answered, never the
// alias (documented).
func (d *Driver) Conventions() driver.Conventions {
	return driver.Conventions{RequestIDHeader: requestIDHeader, AuthFirst: true, ModelVersion: true}
}

// LimitPolicy: the real limits per organization, in requests and tokens
// per second (documented); no rate-limit headers are documented but
// retry-after. The account is the organization; tokens are not reserved.
func (d *Driver) LimitPolicy() driver.LimitPolicy {
	return driver.LimitPolicy{Entities: []string{"ip", "key", "project", "account"}, TPMReserve: "none", ResetFormat: "seconds"}
}

// Declaration: models of the typesafe dialect, not mounted by default, no
// option. ModelExtra are the fields of a GET /v1/models item besides name.
func (d *Driver) Declaration() config.DriverDecl {
	return config.DriverDecl{
		Dialects:   []string{config.DialectTypeSafe},
		ModelExtra: []string{"description", "release_date"},
	}
}

// EngineDeclaration: the engine's defaults (simulated tokenizer, no prompt
// cache).
func (d *Driver) EngineDeclaration() driver.EngineDecl { return driver.EngineDecl{} }

// Extra serves /health (200 with no body and no request id) and
// /openapi.json.
func (d *Driver) Extra(_ driver.Kind, w core.ResponseWriter, h driver.Headers, _ []byte, _ driver.ExtraContext) {
	req := &core.Request{Driver: d.Name()}
	if mh, ok := h.(driver.MapHeaders); ok {
		req.Headers = mh
	}
	switch _, path := driver.RouteOf(h); path {
	case pathHealth:
		w.Status(200)
		w.Header("Content-Length", "0")
		_ = w.Flush()
	case pathOpenAPI:
		writeJSON(w, req, openAPI, nil)
	default:
		d.WriteError(w, req, &core.Error{Kind: core.ErrNotFound}, nil)
	}
}

// WriteRouteMiss answers what no route serves as the real API does, the
// key never looked at (observed): a trailing slash on a served path is a
// 307 to the path without it; a wrong method is a 405 with Allow; anything
// else is a 404.
func (d *Driver) WriteRouteMiss(w core.ResponseWriter, req *core.Request, miss driver.RouteMiss, _ *core.Error) {
	if len(miss.Allow) > 0 {
		e := &core.Error{Kind: core.ErrMethodNotAllowed, Extra: map[string]any{"header:allow": strings.Join(miss.Allow, ", ")}}
		d.WriteError(w, req, e, nil)
		return
	}
	if trimmed := strings.TrimSuffix(miss.Path, "/"); trimmed != miss.Path && d.serves(trimmed) {
		w.Status(307)
		w.Header("Content-Length", "0")
		w.Header("Location", driver.Origin(req)+trimmed)
		w.Header(requestIDHeader, requestIDOf(req))
		_ = w.Flush()
		return
	}
	d.WriteError(w, req, &core.Error{Kind: core.ErrNotFound}, nil)
}

func (d *Driver) serves(path string) bool {
	for _, r := range d.Routes() {
		if r.Path == path {
			return true
		}
	}
	return false
}

// writeJSON writes a 200 JSON body with the request id and extra headers.
func writeJSON(w core.ResponseWriter, req *core.Request, body []byte, headers map[string]string) {
	w.Status(200)
	w.Header("Content-Type", "application/json")
	w.Header("Content-Length", strconv.Itoa(len(body)))
	for k, v := range headers {
		w.Header(k, v)
	}
	if headers[requestIDHeader] == "" {
		w.Header(requestIDHeader, requestIDOf(req))
	}
	_, _ = w.Write(body)
	_ = w.Flush()
}
