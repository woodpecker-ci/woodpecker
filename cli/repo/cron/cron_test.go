package cron

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/cli/common"
)

func TestCronCommandsSendID(t *testing.T) {
	tests := []struct {
		command    *cli.Command
		wantMethod string
	}{
		{command: cronShowCmd, wantMethod: http.MethodGet},
		{command: cronUpdateCmd, wantMethod: http.MethodPatch},
		{command: cronDeleteCmd, wantMethod: http.MethodDelete},
	}

	for _, tt := range tests {
		t.Run(tt.command.Name, func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method+" "+r.URL.Path)
				_, _ = io.WriteString(w, "{}")
			}))
			defer server.Close()

			root := &cli.Command{
				Name:     "woodpecker-cli",
				Flags:    common.GlobalFlags,
				Commands: []*cli.Command{tt.command},
			}
			err := root.Run(t.Context(), []string{
				"woodpecker-cli", "--server", server.URL, "--token", "token",
				tt.command.Name, "--id", "7", "1",
			})

			require.NoError(t, err)
			assert.Equal(t, []string{tt.wantMethod + " /api/repos/1/cron/7"}, requests)
		})
	}
}
