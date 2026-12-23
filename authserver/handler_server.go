package authserver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang/gddo/httputil/header"
	"github.com/gorilla/mux"
	httphelper "github.com/zitadel/oidc/v3/pkg/http"
	"github.com/zitadel/oidc/v3/pkg/op"
)

const (
	jwksEndpoint = "jwks.json"
	// oidcDevMode names the environment variable that allows an http issuer when set.
	oidcDevMode = "ZITADEL_OIDC_DEV"
)

type ServerConfig struct {
	Issuer  string
	Key     string
	Storage op.Storage
	Binding browserBinding
}

func Server(_ context.Context, cfg ServerConfig) (*mux.Router, error) {
	if len(cfg.Binding.key) == 0 {
		return nil, errors.New("browser binding key is empty")
	}

	opts := []op.Option{
		op.WithHttpInterceptors(jsonToFormHandler(), cfg.Binding.interceptor()),
		op.WithCustomEndSessionEndpoint(op.NewEndpoint(logoutEndpoint)),
		op.WithCustomKeysEndpoint(op.NewEndpoint(jwksEndpoint)),
		// CORS is left to the host server, which mounts these handlers next to its own routes.
		op.WithCORSOptions(nil),
	}
	if _, ok := os.LookupEnv(oidcDevMode); ok {
		opts = append(opts, op.WithAllowInsecure())
	}

	provider, err := op.NewProvider(
		&op.Config{
			CryptoKey:             sha256.Sum256([]byte(cfg.Key)),
			GrantTypeRefreshToken: true,
		},
		cfg.Storage,
		op.StaticIssuer(cfg.Issuer),
		opts...,
	)
	if err != nil {
		return nil, err
	}

	return muxRouter(provider, cfg.Storage)
}

// muxRouter copies the provider's routes onto a gorilla router, each wrapped in the provider's middleware.
// The device authorization endpoint is left out because the storage does not support that grant.
func muxRouter(provider *op.Provider, storage op.Storage) (*mux.Router, error) {
	routes, ok := provider.Handler.(chi.Routes)
	if !ok {
		return nil, errors.New("oidc provider handler is not a chi router")
	}

	middleware := chi.Chain(routes.Middlewares()...)
	skip := provider.DeviceAuthorizationEndpoint().Relative()
	jwks := provider.KeysEndpoint().Relative()

	r := mux.NewRouter()
	for _, route := range routes.Routes() {
		if route.Pattern == skip {
			continue
		}
		h, ok := route.Handlers["*"]
		if !ok {
			return nil, errors.New("oidc route " + route.Pattern + " does not accept every method")
		}
		if ks, ok := storage.(keySetProvider); ok && route.Pattern == jwks {
			h = keysHandler(ks)
		}
		r.Handle(route.Pattern, middleware.Handler(h))
	}
	return r, nil
}

type keySetProvider interface {
	GetKeySet(context.Context) (*jose.JSONWebKeySet, error)
}

// keysHandler serves the full key set, certificate chains included, which the provider's own handler drops.
func keysHandler(k keySetProvider) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keySet, err := k.GetKeySet(r.Context())
		if err != nil {
			httphelper.MarshalJSONWithStatus(w, err, http.StatusInternalServerError)
			return
		}
		httphelper.MarshalJSON(w, keySet)
	})
}

func jsonToFormHandler() func(handler http.Handler) http.Handler {
	return func(handler http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/oauth/token" {
				handler.ServeHTTP(w, r)
				return
			}

			if r.Header.Get("Content-Type") != "" {
				value, _ := header.ParseValueAndParams(r.Header, "Content-Type")
				if value != "application/json" {
					// Content-Type header is not application/json
					handler.ServeHTTP(w, r)
					return
				}
			}

			if err := r.ParseForm(); err != nil {
				return
			}

			var result map[string]string

			if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			for key, value := range result {
				r.Form.Set(key, value)
			}

			handler.ServeHTTP(w, r)
		})
	}
}
