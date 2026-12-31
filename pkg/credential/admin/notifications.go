package admin

import "github.com/vislake/speed/pkg/notification"

const (
	// NotificationInvalidated is the type of the notice that tells the owner
	// a credential stopped working.
	NotificationInvalidated = "credential.admin.credential.invalidated"
	// NotificationExpiring is the type of the notice that tells the owner a
	// credential is about to expire.
	NotificationExpiring = "credential.admin.credential.expiring"
)

const (
	notifyParamName     = "name"
	notifyParamReason   = "reason"
	notifyParamDeadline = "deadline"

	notifyGroup         = "credential"
	notifyGroupTitleKey = "credential.admin.group.credential"
)

// invalidationReasons are the reasons a credential event carries.
var invalidationReasons = []string{"rejected", "logged-out", "expired"}

func invalidationReasonKey(reason string) string {
	return NotificationInvalidated + ".reason." + reason
}

func invalidatedSpec() notification.TypeSpec {
	return notificationSpec(NotificationInvalidated, notifyParamName, notifyParamReason)
}

func expiringSpec() notification.TypeSpec {
	return notificationSpec(NotificationExpiring, notifyParamName, notifyParamDeadline)
}

func notificationSpec(key string, params ...string) notification.TypeSpec {
	return notification.TypeSpec{
		Key:                    key,
		Group:                  notifyGroup,
		TitleKey:               key + ".title",
		GroupTitleKey:          notifyGroupTitleKey,
		DefaultChannels:        []notification.Channel{notification.ChannelInApp},
		Unsubscribable:         true,
		RecipientVisibleParams: params,
	}
}
