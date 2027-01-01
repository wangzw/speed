package admin

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	typePrefix = "urn:speed:credential:"

	notFoundCode            = "not-found"
	userRequiredCode        = "user-required"
	authorizationBusyCode   = "authorization-busy"
	authorizationFailedCode = "authorization-failed"
	invalidCode             = "invalid"
	addressNotAllowedCode   = "address-not-allowed"
	nameTakenCode           = "name-taken"
	idTakenCode             = "id-taken"
	inUseCode               = "in-use"
	quotaExceededCode       = "quota-exceeded"
	accountChangedCode      = "account-changed"
	upstreamCode            = "upstream"
	unsupportedCode         = "unsupported"
)

type failureRow struct {
	sentinel error
	status   int
	typ      string
}

// failureTable is read in order and the first match wins. ErrIDTaken comes
// before ErrInvalidSpec because an error for a reused ID satisfies both.
var failureTable = []failureRow{
	{credential.ErrNotFound, http.StatusNotFound, typePrefix + notFoundCode},
	{credential.ErrNotPermitted, http.StatusNotFound, typePrefix + notFoundCode},
	{credential.ErrUnavailable, http.StatusNotFound, typePrefix + notFoundCode},
	{credential.ErrIDTaken, http.StatusConflict, typePrefix + idTakenCode},
	{credential.ErrInvalidUse, http.StatusBadRequest, typePrefix + invalidCode},
	{credential.ErrInvalidSpec, http.StatusBadRequest, typePrefix + invalidCode},
	{credential.ErrUnknownKind, http.StatusBadRequest, typePrefix + invalidCode},
	{credential.ErrUnknownKey, http.StatusBadRequest, typePrefix + invalidCode},
	{credential.ErrNameTaken, http.StatusConflict, typePrefix + nameTakenCode},
	{credential.ErrInUse, http.StatusConflict, typePrefix + inUseCode},
	{credential.ErrQuotaExceeded, http.StatusConflict, typePrefix + quotaExceededCode},
	{credential.ErrAccountChange, http.StatusConflict, typePrefix + accountChangedCode},
	{credential.ErrPending, http.StatusConflict, typePrefix + authorizationBusyCode},
	{credential.ErrAuthFailed, http.StatusConflict, typePrefix + authorizationFailedCode},
	{credential.ErrAddressNotAllowed, http.StatusBadGateway, typePrefix + addressNotAllowedCode},
	{credential.ErrUpstream, http.StatusBadGateway, typePrefix + upstreamCode},
	{credential.ErrRejected, http.StatusBadGateway, typePrefix + upstreamCode},
	{credential.ErrBadParams, http.StatusBadGateway, typePrefix + upstreamCode},
	{credential.ErrUnsupported, http.StatusNotImplemented, typePrefix + unsupportedCode},
}

// faultOf maps a sentinel of the credential package, possibly wrapped, to the
// fault it is answered with. ok is false for any other error. The fault never
// carries the text of err.
func faultOf(err error) (fault speedhttp.Fault, ok bool) {
	for _, row := range failureTable {
		if errors.Is(err, row.sentinel) {
			return speedhttp.Fault{Status: row.status, Type: row.typ}, true
		}
	}
	return speedhttp.Fault{}, false
}

// failureOf is the error a handler returns for err, which came from op. A
// fault stays as it is, a mapped sentinel becomes its fault, and anything else
// becomes a bare 500 whose cause is written to logger only.
func failureOf(logger *slog.Logger, op string, err error) error {
	if fault, ok := errors.AsType[speedhttp.Fault](err); ok {
		return fault
	}
	if mapped, ok := faultOf(err); ok {
		return mapped
	}
	logger.Error("the credential operation failed with an error the mapping does not cover",
		slog.String("op", op), slog.String("cause", err.Error()))
	return speedhttp.Fault{Status: http.StatusInternalServerError}
}

func invalidRequest() error {
	return speedhttp.Fault{Status: http.StatusBadRequest, Type: typePrefix + invalidCode}
}

func userRequired() error {
	return speedhttp.Fault{Status: http.StatusForbidden, Type: typePrefix + userRequiredCode}
}
