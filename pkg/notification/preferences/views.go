package preferences

import "github.com/vislake/speed/pkg/notification"

// Channel is one channel as a response body renders it.
type Channel string

// The closed channel set, taken from the notification capability so that the
// vocabulary has one source.
const (
	ChannelInApp Channel = Channel(notification.ChannelInApp)
	ChannelEmail Channel = Channel(notification.ChannelEmail)
	ChannelSMS   Channel = Channel(notification.ChannelSMS)
)

// Enum publishes the closed set the channel vocabulary carries.
func (Channel) Enum() []interface{} {
	return []interface{}{string(ChannelInApp), string(ChannelEmail), string(ChannelSMS)}
}

// Description publishes what the channel vocabulary means, so the fragment
// describes the component rather than listing its values alone.
func (Channel) Description() string {
	return "A delivery channel the capability carries: in_app writes a row the inbox reads, email goes " +
		"through the mail capability's sender, and sms goes through the SMS registry's sender. The set is closed."
}

// NotificationType is one taxonomy entry as GET /types shows it.
type NotificationType struct {
	_ struct{} `description:"One notification type as declared by the business module that owns it; the taxonomy is fixed at startup and read-only for the life of the process."`

	// Key is the globally unique type key; two modules declaring one key fail the
	// process startup.
	Key string `json:"key" required:"true" description:"The globally unique type key; two modules declaring one key fail the process startup."`
	// Group is the grouping label the declaring module assigns.
	Group string `json:"group" required:"true" description:"The grouping label the declaring module assigns to the type."`
	// Title is the type's readable name rendered in the negotiated language,
	// falling back to the default language; empty when the declaration names no
	// title key or no language carries an entry for it.
	Title string `json:"title" required:"true" description:"The type's readable name rendered in the negotiated language, falling back to the default language; empty when the declaration names no title key or no language carries an entry for it."`
	// GroupTitle is the group's readable name rendered in the negotiated language,
	// falling back to the default language; when any declaration in the group names
	// a group title key it renders from that declaration's entry, and it is empty
	// when no declaration in the group names one or no language carries an entry
	// for it.
	GroupTitle string `json:"group_title" required:"true" description:"The group's readable name rendered in the negotiated language, falling back to the default language; when any declaration in the group names a group title key it renders from that declaration's entry, and it is empty when no declaration in the group names one or no language carries an entry for it."`
	// DefaultChannels is the set a recipient gets when no preference row is stored.
	DefaultChannels []Channel `json:"default_channels" required:"true" description:"The channels a recipient gets for this type when no preference row is stored. Non-empty, free of duplicates, and drawn from the channel set."`
	// Unsubscribable reports whether a recipient may change the type's channel set;
	// false makes writes answer 409.
	Unsubscribable bool `json:"unsubscribable" required:"true" description:"Whether a recipient may change this type's channel set. False means writes answer 409 and the effective set is always default_channels."`
	// RecipientVisibleParams is the parameter names the declaring module allows to
	// be shown; stored but not interpreted here.
	RecipientVisibleParams []string `json:"recipient_visible_params" required:"true" description:"The parameter names the declaring module allows to be shown to the recipient. This module stores and returns the list but does not interpret it."`
}

func typeViewOf(spec notification.TypeSpec, title, groupTitle string) NotificationType {
	return NotificationType{
		Key:                    spec.Key,
		Group:                  spec.Group,
		Title:                  title,
		GroupTitle:             groupTitle,
		DefaultChannels:        channelNames(spec.DefaultChannels),
		Unsubscribable:         spec.Unsubscribable,
		RecipientVisibleParams: append([]string{}, spec.RecipientVisibleParams...),
	}
}

// NotificationPreference is one recipient's row in the GET /preferences matrix:
// the type, its group, the effective channel set and whether the channels came
// from a stored row (true) or the type's default channels (false).
type NotificationPreference struct {
	_ struct{} `description:"One row of the caller's preference matrix: a notification type and the channels that type's dispatches would go out under for the caller."`

	// TypeKey is the notification type key this row describes.
	TypeKey string `json:"type_key" required:"true" description:"The notification type key this row describes."`
	// Group is the type's grouping label, copied from its declaration.
	Group string `json:"group" required:"true" description:"The type's grouping label, copied from its declaration."`
	// Channels is the caller's effective channel set: the stored channels when a
	// row exists, otherwise the type's defaults.
	Channels []Channel `json:"channels" required:"true" description:"The caller's effective channel set for the type: the stored channels when a row exists, otherwise the type's default channels; a type that cannot be unsubscribed always carries its default channels."`
	// Explicit reports whether the channels came from a stored row rather than the
	// defaults.
	Explicit bool `json:"explicit" required:"true" description:"True when the channels came from a stored row, false when they are the type's default channels"`
}

func channelNames(channels []notification.Channel) []Channel {
	out := make([]Channel, len(channels))
	for i, channel := range channels {
		out[i] = Channel(channel)
	}
	return out
}

func channelStrings(channels []notification.Channel) []string {
	out := make([]string, len(channels))
	for i, channel := range channels {
		out[i] = string(channel)
	}
	return out
}
