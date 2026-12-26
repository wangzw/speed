package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/notification/preferences"
)

const notificationModuleName = "notification.access"

const notificationEndpoint = "api"

const recipientLayerName = "notification.access.recipient"

// notificationRoutes is the notification capability's route set, each as the
// entry point registered it: the HTTP method and the path, with gin's :param
// forms.
var notificationRoutes = []struct {
	method string
	path   string
}{
	{http.MethodGet, "/api/v1/notifications/messages"},
	{http.MethodGet, "/api/v1/notifications/messages/unread-count"},
	{http.MethodPost, "/api/v1/notifications/messages/read-all"},
	{http.MethodPost, "/api/v1/notifications/messages/:message_id/read"},
	{http.MethodGet, "/api/v1/notifications/types"},
	{http.MethodGet, "/api/v1/notifications/preferences"},
	{http.MethodPut, "/api/v1/notifications/preferences/:type_key/:channel"},
	{http.MethodGet, "/api/v1/notifications/stream"},
}

func init() { core.ProcessRegistry.Register(notificationModule()) }

func notificationModule() core.Module {
	return core.Module{
		Name: notificationModuleName,
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			if err := wireDemoRecipient(reg); err != nil {
				return err
			}
			gate, err := core.Resolve[authz.Gate](reg)
			if err != nil {
				if errors.Is(err, core.ErrMissingProvider) {
					return nil
				}
				return err
			}
			for _, r := range notificationRoutes {
				gate.Open(r.method, r.path)
			}
			return nil
		},
	}
}

// wireDemoRecipient adds the layer naming the preference routes' recipient: the
// caller's effective account, which an impersonation reads as the impersonated
// one. It sits in the recording stage, inside the gateway, outside the guard.
func wireDemoRecipient(reg *core.Registry) error {
	router, err := core.Resolve[speedhttp.Router](reg)
	if errors.Is(err, core.ErrMissingProvider) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: taking up the HTTP entry point: %w", notificationModuleName, err)
	}
	endpoint, err := router.Endpoint(notificationEndpoint)
	if err != nil {
		return fmt.Errorf("%s: looking up the %q endpoint: %w",
			notificationModuleName, notificationEndpoint, err)
	}
	endpoint.Use(speedhttp.Middleware{
		Name:    recipientLayerName,
		Stage:   speedhttp.StageRecord,
		Handler: demoRecipientHandler,
	})
	return nil
}

func demoRecipientHandler(c *gin.Context) {
	if id, ok := authn.FromContext(c.Request.Context()); ok {
		c.Request = c.Request.WithContext(
			preferences.WithRecipient(c.Request.Context(), string(id.Account())))
	}
	c.Next()
}
