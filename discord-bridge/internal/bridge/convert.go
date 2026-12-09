package bridge

import (
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

func convertUser(u *discordgo.User) store.User {
	if u == nil {
		return store.User{}
	}
	rec := store.User{
		ID:          u.ID,
		Username:    u.Username,
		GlobalName:  u.GlobalName,
		DisplayName: displayName(u),
		IsBot:       u.Bot,
	}
	if u.Avatar != "" {
		rec.AvatarURL = u.AvatarURL("128")
	}
	return rec
}

func displayName(u *discordgo.User) string {
	if u == nil {
		return ""
	}
	if u.GlobalName != "" {
		return u.GlobalName
	}
	if u.Username != "" {
		return u.Username
	}
	return u.ID
}

func toStoreChannel(ch *discordgo.Channel, guildName string) store.Channel {
	rec := store.Channel{
		ID:          ch.ID,
		Type:        int(ch.Type),
		Kind:        store.ChannelKind(int(ch.Type)),
		GuildID:     ch.GuildID,
		GuildName:   guildName,
		Name:        ch.Name,
		DisplayName: channelDisplayName(ch),
		Topic:       ch.Topic,
		ParentID:    ch.ParentID,
		Position:    ch.Position,
		Recipients:  make([]store.User, 0, len(ch.Recipients)),
	}
	for _, u := range ch.Recipients {
		if u == nil {
			continue
		}
		rec.Recipients = append(rec.Recipients, convertUser(u))
	}
	return rec
}

func channelDisplayName(ch *discordgo.Channel) string {
	if ch == nil {
		return ""
	}
	switch ch.Type {
	case discordgo.ChannelTypeDM:
		if len(ch.Recipients) > 0 {
			return displayName(ch.Recipients[0])
		}
		if ch.Name != "" {
			return ch.Name
		}
		return "DM"
	case discordgo.ChannelTypeGroupDM:
		if ch.Name != "" {
			return ch.Name
		}
		names := make([]string, 0, len(ch.Recipients))
		for _, u := range ch.Recipients {
			if name := displayName(u); name != "" {
				names = append(names, name)
			}
		}
		switch {
		case len(names) == 0:
			return "Group DM"
		case len(names) <= 3:
			return strings.Join(names, ", ")
		default:
			return strings.Join(names[:3], ", ") + "…"
		}
	default:
		if ch.Name != "" {
			return ch.Name
		}
		return store.ChannelKind(int(ch.Type))
	}
}

// messageReference builds the reply reference required by Discord.
func messageReference(channelID, guildID, messageID string) *discordgo.MessageReference {
	return &discordgo.MessageReference{
		MessageID: messageID,
		ChannelID: channelID,
		GuildID:   guildID,
	}
}
