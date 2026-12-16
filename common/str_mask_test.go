package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMaskSensitiveInfoMasksDomainsAndPreservesFieldPaths(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "preserves indexed json validation field path",
			input: "messages.0.content: Field required",
			want:  "messages.0.content: Field required",
		},
		{
			name:  "preserves nested tool parameter path",
			input: "tools.1.function.name must not be empty",
			want:  "tools.1.function.name must not be empty",
		},
		{
			name:  "masks plain upstream domain",
			input: "failed connecting to api.openai.com and docs.newapi.pro",
			want:  "failed connecting to ***.***.com and ***.***.pro",
		},
		{
			name:  "masks upstream url and ip",
			input: "dial https://sub.domain.co.uk/v1/chat?key=abc on 152.53.39.121",
			want:  "dial https://***.***.co.uk/***/***?key=*** on ***.***.***.***",
		},
		{
			name:  "masks numeric subdomains and modern gtlds",
			input: "service unavailable at relay.example.ai, relay.1.example.com, relay.example.io, relay.example.biz, relay.example.tech, relay.example.tools",
			want:  "service unavailable at ***.***.ai, ***.***.***.com, ***.***.io, ***.***.biz, ***.***.tech, ***.***.tools",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, MaskSensitiveInfo(tc.input))
		})
	}
}
