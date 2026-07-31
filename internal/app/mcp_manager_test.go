package app

import "testing"

func TestMCPServerListEqual(t *testing.T) {
	base := []MCPServerConfig{
		{Name: "fs", Command: "npx", Args: []string{"-y", "server-filesystem"}, Enabled: true, TimeoutSec: 30},
		{Name: "git", Command: "uvx", Args: []string{"mcp-server-git"}, Enabled: false},
	}

	cases := []struct {
		name  string
		left  []MCPServerConfig
		right []MCPServerConfig
		want  bool
	}{
		{
			name:  "identical",
			left:  base,
			right: []MCPServerConfig{base[0], base[1]},
			want:  true,
		},
		{
			name:  "reordered is still equal",
			left:  base,
			right: []MCPServerConfig{base[1], base[0]},
			want:  true,
		},
		{
			name:  "both empty",
			left:  nil,
			right: []MCPServerConfig{},
			want:  true,
		},
		{
			name:  "length differs",
			left:  base,
			right: base[:1],
			want:  false,
		},
		{
			name:  "enabled flipped",
			left:  base,
			right: []MCPServerConfig{{Name: "fs", Command: "npx", Args: []string{"-y", "server-filesystem"}, Enabled: false, TimeoutSec: 30}, base[1]},
			want:  false,
		},
		{
			name:  "command changed",
			left:  base,
			right: []MCPServerConfig{{Name: "fs", Command: "node", Args: []string{"-y", "server-filesystem"}, Enabled: true, TimeoutSec: 30}, base[1]},
			want:  false,
		},
		{
			name:  "args changed",
			left:  base,
			right: []MCPServerConfig{{Name: "fs", Command: "npx", Args: []string{"-y", "server-git"}, Enabled: true, TimeoutSec: 30}, base[1]},
			want:  false,
		},
		{
			name:  "timeout changed",
			left:  base,
			right: []MCPServerConfig{{Name: "fs", Command: "npx", Args: []string{"-y", "server-filesystem"}, Enabled: true, TimeoutSec: 60}, base[1]},
			want:  false,
		},
		{
			name:  "renamed server",
			left:  base,
			right: []MCPServerConfig{{Name: "files", Command: "npx", Args: []string{"-y", "server-filesystem"}, Enabled: true, TimeoutSec: 30}, base[1]},
			want:  false,
		},
		{
			name:  "env changed",
			left:  []MCPServerConfig{{Name: "fs", Command: "npx", Enabled: true, Env: map[string]string{"ROOT": "/a"}}},
			right: []MCPServerConfig{{Name: "fs", Command: "npx", Enabled: true, Env: map[string]string{"ROOT": "/b"}}},
			want:  false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := mcpServerListEqual(testCase.left, testCase.right); got != testCase.want {
				t.Fatalf("mcpServerListEqual = %v, want %v", got, testCase.want)
			}
		})
	}
}
