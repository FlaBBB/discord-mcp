package bridge

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestChannelDisplayName(t *testing.T) {
	cases := []struct {
		name    string
		channel *discordgo.Channel
		want    string
	}{
		{
			name:    "dm",
			channel: &discordgo.Channel{Type: discordgo.ChannelTypeDM, Recipients: []*discordgo.User{{ID: "1", Username: "alice", GlobalName: "Alice"}}},
			want:    "Alice",
		},
		{
			name:    "named group dm",
			channel: &discordgo.Channel{Type: discordgo.ChannelTypeGroupDM, Name: "Project", Recipients: []*discordgo.User{{Username: "a"}}},
			want:    "Project",
		},
		{
			name:    "unnamed group dm",
			channel: &discordgo.Channel{Type: discordgo.ChannelTypeGroupDM, Recipients: []*discordgo.User{{Username: "a"}, {Username: "b"}}},
			want:    "a, b",
		},
		{
			name:    "guild text",
			channel: &discordgo.Channel{Type: discordgo.ChannelTypeGuildText, Name: "general"},
			want:    "general",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := channelDisplayName(tc.channel); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSnowflakeDetection(t *testing.T) {
	if !isSnowflake("123456789012345678") {
		t.Fatal("valid snowflake rejected")
	}
	for _, bad := range []string{"", "123", "hello", "12345678901234567x"} {
		if isSnowflake(bad) {
			t.Fatalf("invalid snowflake accepted: %q", bad)
		}
	}
}

func TestSafeFilename(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd": "passwd",
		"a/b\\c.txt":       "b_c.txt",
		"":                 "attachment",
		"..":               "attachment",
		"report:2026?.pdf": "report_2026_.pdf",
	}
	for in, want := range cases {
		if got := safeFilename(in); got != want {
			t.Errorf("safeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSuperPropertiesDecode(t *testing.T) {
	raw := superProperties("test-agent")
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	var props map[string]any
	if err := json.Unmarshal(decoded, &props); err != nil {
		t.Fatal(err)
	}
	if props["browser_user_agent"] != "test-agent" {
		t.Fatalf("props = %v", props)
	}
	if props["browser"] != "Discord Client" {
		t.Fatalf("props = %v", props)
	}
}
