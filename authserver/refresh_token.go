package authserver

import (
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

type refreshTokenClaims struct {
	TokenUse    string                   `json:"token_use"`
	JWTID       string                   `json:"jti"`
	AuthID      string                   `json:"auth_id"`
	AMR         []string                 `json:"amr"`
	Issuer      string                   `json:"iss"`
	Subject     string                   `json:"sub"`
	Scope       oidc.SpaceDelimitedArray `json:"scope"`
	Audience    oidc.Audience            `json:"aud"`
	APIAudience oidc.Audience            `json:"api_aud,omitempty"`
	IssuedAt    oidc.Time                `json:"iat"`
	ExpiresAt   oidc.Time                `json:"exp"`
	ClientID    string                   `json:"client_id"`
	AuthTime    oidc.Time                `json:"auth_time"`
}

func (c *refreshTokenClaims) GetClientID() string {
	return c.ClientID
}

func (c *refreshTokenClaims) GetScopes() []string {
	return c.Scope
}

func (c *refreshTokenClaims) SetCurrentScopes(scopes []string) {
	c.Scope = scopes
}

func (c *refreshTokenClaims) GetIssuer() string {
	return c.Issuer
}

func (c *refreshTokenClaims) GetSubject() string {
	return c.Subject
}

func (c *refreshTokenClaims) GetAudience() []string {
	if len(c.APIAudience) == 0 {
		return c.Audience
	}
	return c.APIAudience
}

func (c *refreshTokenClaims) GetExpiration() time.Time {
	return c.ExpiresAt.AsTime()
}

func (c *refreshTokenClaims) GetIssuedAt() time.Time {
	return c.IssuedAt.AsTime()
}

func (c *refreshTokenClaims) GetAuthTime() time.Time {
	return c.AuthTime.AsTime()
}

func (c *refreshTokenClaims) GetAMR() []string {
	return c.AMR
}

func (c *refreshTokenClaims) GetNonce() string {
	panic("unsupported")
}

func (c *refreshTokenClaims) GetAuthenticationContextClassReference() string {
	panic("unsupported")
}

func (c *refreshTokenClaims) GetAuthorizedParty() string {
	panic("unsupported")
}

func (c *refreshTokenClaims) SetSignatureAlgorithm(algorithm jose.SignatureAlgorithm) {}
