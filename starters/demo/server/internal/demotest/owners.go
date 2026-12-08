package demotest

// ExpectedOwners returns the prefix-to-endpoint table the claim cases judge
// against. Each call answers a fresh map.
func ExpectedOwners() map[string]string {
	return map[string]string{
		"/api":             "api",
		"/mcp":             "mcp",
		"/api/v1/auth":     "account",
		"/api/v1/features": "account",
		"/api/v1/orgs":     "account",
		"/.well-known/oauth-authorization-server": "account",
		"/.well-known/oauth-protected-resource":   "account",
		"/api/v1/system/auth":                     "admin",
		"/api/v1/system/audit":                    "admin",
		"/api/v1/system/permissions":              "admin",
		"/api/v1/system/settings":                 "admin",
		"/api/v1/system/sms":                      "admin",
		"/api/v1/system/tenants":                  "admin",
		"/content":                                "content",
		"/health":                                 "ops",
		"/ready":                                  "ops",
		"/openapi.json":                           "ops",
	}
}
