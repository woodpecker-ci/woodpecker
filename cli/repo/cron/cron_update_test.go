package cron

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/woodpecker-go/woodpecker"
	"go.woodpecker-ci.org/woodpecker/v3/woodpecker-go/woodpecker/mocks"
)

func TestUpdateCronBranch(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantLookup bool
		wantBranch string
	}{
		{name: "flag not set keeps the current branch", wantLookup: true, wantBranch: "develop"},
		{name: "empty flag resets the branch", args: []string{"--branch", ""}},
		{name: "flag sets the branch", args: []string{"--branch", "main"}, wantBranch: "main"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := mocks.NewMockClient(t)
			if tt.wantLookup {
				client.On("CronGet", int64(1), mock.Anything).Return(&woodpecker.Cron{Branch: "develop"}, nil)
			}
			client.On("CronUpdate", int64(1), mock.MatchedBy(func(in *woodpecker.Cron) bool {
				return assert.Equal(t, tt.wantBranch, in.Branch)
			})).Return(&woodpecker.Cron{}, nil)

			command := &cli.Command{
				Flags: cronUpdateCmd.Flags,
				Action: func(_ context.Context, c *cli.Command) error {
					_, err := updateCron(c, client, 1)
					return err
				},
			}
			args := append([]string{"update", "--id", "7", "--name", "nightly"}, tt.args...)
			require.NoError(t, command.Run(t.Context(), args))
		})
	}
}
