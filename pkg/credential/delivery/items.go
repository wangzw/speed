package delivery

import (
	"encoding/json"
	"fmt"
	"slices"
)

// form is the shape of an item; formFile and formHelper are also the form
// label of the credential.deliveries metric.
type form string

const (
	formEnv    form = "env"
	formFile   form = "file"
	formHelper form = "helper"
)

// itemForm returns the form of it, or false unless exactly one of Env, File
// and Helper is set.
func itemForm(it Item) (form, bool) {
	var f form
	n := 0
	if it.Env != "" {
		f, n = formEnv, n+1
	}
	if it.File != nil {
		f, n = formFile, n+1
	}
	if it.Helper != nil {
		f, n = formHelper, n+1
	}
	if n != 1 {
		return "", false
	}
	return f, true
}

// The calling conventions a HelperTarget.Protocol names.
const (
	protocolGit      = "git-credential"
	protocolAWS      = "aws-credential-process"
	protocolDocker   = "docker-credential"
	protocolSSHAgent = "ssh-agent"
	protocolPlain    = "plain"
)

// protocolSpec is what the delivery layer knows of one calling convention.
type protocolSpec struct {
	// slots are the slot names a Route may fill.
	slots []string
	// host reports that the request names a host to match Route.Host against.
	host bool
}

var protocols = map[string]protocolSpec{
	protocolGit:      {slots: []string{"username", "password"}, host: true},
	protocolAWS:      {slots: []string{"AccessKeyId", "SecretAccessKey", "SessionToken"}},
	protocolDocker:   {slots: []string{"Username", "Secret"}, host: true},
	protocolSSHAgent: {slots: []string{"key"}},
	protocolPlain:    {slots: []string{"value"}},
}

// lookupProtocol returns the convention named name, or false when it is not
// known.
func lookupProtocol(name string) (protocolSpec, bool) {
	p, ok := protocols[name]
	return p, ok
}

// hasSlot reports whether the convention has the slot.
func (p protocolSpec) hasSlot(slot string) bool {
	return slices.Contains(p.slots, slot)
}

// encodePlan encodes p as the JSON object stored in the plan column. A nil
// and an empty Dirs, and a nil and a zero User, encode differently.
func encodePlan(p Plan) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("delivery: encode plan: %w", err)
	}
	return string(b), nil
}

// decodePlan decodes what encodePlan produced.
func decodePlan(s string) (Plan, error) {
	var p Plan
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return Plan{}, fmt.Errorf("delivery: decode plan: %w", err)
	}
	return p, nil
}
