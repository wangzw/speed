package authorize

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// The two well-known prefixes this module publishes and the headers every
// answer carries.
const (
	wellKnownAuthorizationServer = "/.well-known/oauth-authorization-server"
	wellKnownProtectedResource   = "/.well-known/oauth-protected-resource"

	metadataCacheControl = "public, max-age=300"
)

// authorizationServerMetadata is the document RFC 8414 publishes.
type authorizationServerMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RevocationEndpoint                         string   `json:"revocation_endpoint"`
	JWKSURI                                    string   `json:"jwks_uri"`
	ResponseTypesSupported                     []string `json:"response_types_supported"`
	GrantTypesSupported                        []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported"`
	AuthorizationResponseISSParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
	ClientIDMetadataDocumentSupported          bool     `json:"client_id_metadata_document_supported"`
}

// protectedResourceMetadata is the document RFC 9728 publishes.
type protectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
}

// mountMetadata registers the root-path discovery routes on the endpoint the
// module's ordinary routes live on, each paired with its exemption.
func (p *product) mountMetadata(reg *core.Registry) error {
	router, err := core.Resolve[speedhttp.Router](reg)
	if err != nil {
		return fmt.Errorf("%s%s: taking up the HTTP entry point to publish the metadata documents: %w",
			diagnosticPrefix, ModuleName, err)
	}
	gate, err := core.Resolve[authn.Gate](reg)
	if err != nil {
		return fmt.Errorf("%s%s: taking up the authentication gateway to exempt the metadata routes: %w",
			diagnosticPrefix, ModuleName, err)
	}
	endpoint, err := router.Endpoint(p.mounter.Endpoint())
	if err != nil {
		return fmt.Errorf("%s%s: the metadata routes are published on the endpoint %q: %w",
			diagnosticPrefix, ModuleName, p.mounter.Endpoint(), err)
	}
	p.registerMetadata(endpoint, gate)
	return nil
}

// registerMetadata registers the discovery routes and their exemptions. The
// two protected-resource routes share one prefix: the bare path answers the
// root resource and the wildcard answers a path under it.
func (p *product) registerMetadata(endpoint speedhttp.Endpoint, gate authn.Gate) {
	routes := []struct {
		path    string
		handler gin.HandlerFunc
	}{
		{authorizationServerMetadataPath(p.addresses.Issuer), p.handleAuthorizationServerMetadata},
		{wellKnownProtectedResource, p.handleProtectedResourceMetadata},
		{wellKnownProtectedResource + "/*path", p.handleProtectedResourceMetadata},
	}
	for _, route := range routes {
		endpoint.Route(http.MethodGet, route.path, route.handler)
		gate.Exempt(p.mounter.Endpoint(), http.MethodGet, route.path)
	}
}

// authorizationServerMetadataPath is the well-known path the issuer's metadata
// is published at: the prefix with the issuer URL's path appended.
func authorizationServerMetadataPath(issuer string) string {
	u, err := url.Parse(issuer)
	if err != nil {
		return wellKnownAuthorizationServer
	}
	return wellKnownAuthorizationServer + strings.TrimRight(u.EscapedPath(), "/")
}

func (p *product) handleAuthorizationServerMetadata(c *gin.Context) {
	base := strings.TrimRight(p.mounter.BaseIn(speedhttp.Scope("")), "/")
	grants := p.registrar.Grants()
	authMethods := []string{"none"}
	if slices.Contains(grants, grant.ClientCredentials) {
		authMethods = append(authMethods, "client_secret_basic", "client_secret_post")
	}
	doc := authorizationServerMetadata{
		Issuer:                            p.addresses.Issuer,
		AuthorizationEndpoint:             p.origin + base + authorizePath,
		TokenEndpoint:                     p.origin + base + "/token",
		RevocationEndpoint:                p.origin + base + "/token/revoke",
		JWKSURI:                           p.origin + base + "/jwks.json",
		ResponseTypesSupported:            []string{responseTypeCode},
		GrantTypesSupported:               grants,
		CodeChallengeMethodsSupported:     []string{pkceMethodS256},
		TokenEndpointAuthMethodsSupported: authMethods,
		AuthorizationResponseISSParameterSupported: true,
		ClientIDMetadataDocumentSupported:          p.setting.clientMetadata(),
	}
	c.Header("Cache-Control", metadataCacheControl)
	c.JSON(http.StatusOK, doc)
}

func (p *product) handleProtectedResourceMetadata(c *gin.Context) {
	resource := p.origin + c.Param("path")
	if !p.addresses.Within(resource) &&
		(c.Param("path") != "" || !p.addresses.Within(p.origin+"/")) {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", metadataCacheControl)
	c.JSON(http.StatusOK, protectedResourceMetadata{
		Resource:               resource,
		AuthorizationServers:   []string{p.addresses.Issuer},
		BearerMethodsSupported: []string{"header"},
	})
}
