package manager

import "github.com/vislake/speed/pkg/credential"

// The names of the built-in kinds that need no implementation from the module.
const (
	kindStatic    = "static"
	kindDirectory = "directory"
)

// builtinKinds returns the resource declarations of the five built-in kinds:
// static, oauth, directory, ssh-key and ssh-agent. None carries an
// implementation: the kind registry puts the manager's oauth renewer and ssh
// signers into the kinds of the three names it binds when they are looked up.
// An ssh-agent kind is declared whether or not any agent is configured.
func builtinKinds() []credential.Kind {
	return []credential.Kind{
		builtinStaticKind(),
		builtinOAuthKind(),
		builtinDirectoryKind(),
		builtinSSHKeyKind(),
		builtinSSHAgentKind(),
	}
}

// builtinStaticKind is a value kind whose registered fields are arbitrary and
// handed to the holder as registered.
func builtinStaticKind() credential.Kind {
	return credential.Kind{Name: kindStatic, Form: credential.FormValue, FreeForm: true}
}

// builtinOAuthKind is a value kind that only an Authorizer can create.
func builtinOAuthKind() credential.Kind {
	return credential.Kind{
		Name:    kindOAuth,
		Form:    credential.FormValue,
		Auth:    true,
		Outputs: []string{"access_token", "token_type"},
	}
}

// builtinDirectoryKind is the generic directory kind, which is not refreshed.
func builtinDirectoryKind() credential.Kind {
	return credential.Kind{Name: kindDirectory, Form: credential.FormDirectory}
}

// builtinSSHKeyKind is a signing kind that keeps a private key.
func builtinSSHKeyKind() credential.Kind {
	return credential.Kind{
		Name:           kindSSHKey,
		Form:           credential.FormSigning,
		Inputs:         []string{"private_key"},
		OptionalInputs: []string{"passphrase"},
	}
}

// builtinSSHAgentKind is a signing kind that names an agent of the deployment.
func builtinSSHAgentKind() credential.Kind {
	return credential.Kind{
		Name:           kindSSHAgent,
		Form:           credential.FormSigning,
		Inputs:         []string{"agent"},
		OptionalInputs: []string{"fingerprints"},
	}
}
