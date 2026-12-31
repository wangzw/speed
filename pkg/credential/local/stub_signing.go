package local

import (
	"context"
	"errors"

	"github.com/vislake/speed/pkg/credential/delivery"
)

// SocketAddress is not implemented yet.
func (c *carrier) SocketAddress(context.Context, string, delivery.HelperTarget) (string, error) {
	return "", errors.New("credential.local: SocketAddress is not implemented")
}

// PlaceSocket is not implemented yet.
func (c *carrier) PlaceSocket(context.Context, string, delivery.HelperTarget) error {
	return errors.New("credential.local: PlaceSocket is not implemented")
}

// RemoveSocket is not implemented yet.
func (c *carrier) RemoveSocket(context.Context, string, delivery.HelperTarget) error {
	return errors.New("credential.local: RemoveSocket is not implemented")
}
