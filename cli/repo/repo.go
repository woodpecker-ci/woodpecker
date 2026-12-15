// Copyright 2023 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package repo

import (
	"fmt"
	"io"
	"os"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/cli/output"
	"go.woodpecker-ci.org/woodpecker/v3/cli/repo/cron"
	"go.woodpecker-ci.org/woodpecker/v3/cli/repo/registry"
	"go.woodpecker-ci.org/woodpecker/v3/cli/repo/secret"
	"go.woodpecker-ci.org/woodpecker/v3/woodpecker-go/woodpecker"
)

// Command exports the repository command.
var Command = &cli.Command{
	Name:  "repo",
	Usage: "manage repositories",
	Commands: []*cli.Command{
		repoAddCmd,
		repoChownCmd,
		cron.Command,
		repoListCmd,
		registry.Command,
		repoRemoveCmd,
		repoRepairCmd,
		secret.Command,
		repoShowCmd,
		repoSyncCmd,
		repoUpdateCmd,
	},
}

func repoOutput(c *cli.Command, repos []*woodpecker.Repo, fd ...io.Writer) error {
	var out io.Writer = os.Stdout
	if len(fd) > 0 {
		out = fd[0]
	}

	spec := c.String("output")
	if legacyFmt := c.String("format"); legacyFmt != "" {
		log.Warn().Msgf("the --format flag is deprecated, please use --output instead")

		spec = fmt.Sprintf("go-template={{range . }}%s{{ print \"\\n\" }}{{end}}", legacyFmt)
	}

	r := output.NewRenderer(out)
	r.Register("table", output.NewTableFormatter(
		[]string{"Full_Name", "Branch", "Forge_URL", "Visibility", "SCM_Private", "Active", "Allow_Pull"},
		output.WithFieldFn("TrustedNetwork", func(obj any) string {
			repo, ok := obj.(*woodpecker.Repo)
			if !ok {
				return ""
			}
			return output.YesNo(repo.Trusted.Network)
		}),
		output.WithFieldFn("TrustedSecurity", func(obj any) string {
			repo, ok := obj.(*woodpecker.Repo)
			if !ok {
				return ""
			}
			return output.YesNo(repo.Trusted.Security)
		}),
		output.WithFieldFn("TrustedVolume", func(obj any) string {
			repo, ok := obj.(*woodpecker.Repo)
			if !ok {
				return ""
			}
			return output.YesNo(repo.Trusted.Volumes)
		}),
		output.WithFieldAlias("Is_Active", "Active"),
		output.WithFieldAlias("Is_SCM_Private", "SCM_Private"),
		output.WithNoHeader(c.Bool("output-no-headers")),
	))
	return r.Render(spec, repos, "table", "go-template", "go-format")
}
