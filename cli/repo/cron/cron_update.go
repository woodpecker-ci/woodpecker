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

package cron

import (
	"context"
	"os"
	"text/template"

	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/cli/common"
	"go.woodpecker-ci.org/woodpecker/v3/cli/internal"
	"go.woodpecker-ci.org/woodpecker/v3/woodpecker-go/woodpecker"
)

var cronUpdateCmd = &cli.Command{
	Name:      "update",
	Usage:     "update a cron job",
	ArgsUsage: "[repo-id|repo-full-name]",
	Action:    cronUpdate,
	Flags: []cli.Flag{
		common.RepoFlag,
		&cli.Int64Flag{
			Name:     "id",
			Usage:    "cron id",
			Required: true,
		},
		&cli.StringFlag{
			Name:  "name",
			Usage: "cron name",
		},
		&cli.StringFlag{
			Name:  "branch",
			Usage: "cron branch",
		},
		&cli.StringFlag{
			Name:  "schedule",
			Usage: "cron schedule",
		},
		&cli.BoolFlag{
			Name:        "enabled",
			Usage:       "whether cron is enabled",
			DefaultText: "current setting",
		},
		common.FormatFlag(tmplCronList, true),
	},
}

func cronUpdate(ctx context.Context, c *cli.Command) error {
	repoIDOrFullName := c.String("repository")
	if repoIDOrFullName == "" {
		repoIDOrFullName = c.Args().First()
	}
	client, err := internal.NewClient(ctx, c)
	if err != nil {
		return err
	}
	repoID, err := internal.ParseRepo(client, repoIDOrFullName)
	if err != nil {
		return err
	}
	cron, err := updateCron(c, client, repoID)
	if err != nil {
		return err
	}
	tmpl, err := template.New("_").Parse(c.String("format") + "\n")
	if err != nil {
		return err
	}
	return tmpl.Execute(os.Stdout, cron)
}

func updateCron(c *cli.Command, client woodpecker.Client, repoID int64) (*woodpecker.Cron, error) {
	cronID := c.Int64("id")
	branch := c.String("branch")
	enabled := c.Bool("enabled")
	if !c.IsSet("branch") || !c.IsSet("enabled") {
		// CronUpdate always sends both fields, so keep the values of omitted flags.
		current, err := client.CronGet(repoID, cronID)
		if err != nil {
			return nil, err
		}
		if !c.IsSet("branch") {
			branch = current.Branch
		}
		if !c.IsSet("enabled") {
			enabled = current.Enabled
		}
	}
	return client.CronUpdate(repoID, &woodpecker.Cron{
		ID:       cronID,
		Name:     c.String("name"),
		Branch:   branch,
		Schedule: c.String("schedule"),
		Enabled:  enabled,
	})
}
