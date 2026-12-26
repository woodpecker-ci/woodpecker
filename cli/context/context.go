// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package context

import (
	"context"
	"fmt"
	"os"
	"sort"

	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/cli/common"
	"go.woodpecker-ci.org/woodpecker/v3/cli/internal/config"
	"go.woodpecker-ci.org/woodpecker/v3/cli/output"
)

// Command exports the context command set.
var Command = &cli.Command{
	Name:        "context",
	Aliases:     []string{"ctx"},
	Usage:       "manage contexts",
	Description: "Contexts can be used to manage users on one or multiple servers.\nTo create a new context run the setup command",
	Commands: []*cli.Command{
		listCommand,
		useCommand,
		deleteCommand,
		renameCommand,
	},
}

var listCommand = &cli.Command{
	Name:    "list",
	Aliases: []string{"ls"},
	Usage:   "list all contexts",
	Flags:   []cli.Flag{common.OutputFlag("table"), common.NoHeadersFlag()},
	Action:  listContexts,
}

var useCommand = &cli.Command{
	Name:      "use",
	Usage:     "set the current context",
	ArgsUsage: "<context-name>",
	Action:    useContext,
}

var deleteCommand = &cli.Command{
	Name:      "delete",
	Aliases:   []string{"rm"},
	Usage:     "delete a context",
	ArgsUsage: "<context-name>",
	Action:    deleteContext,
}

var renameCommand = &cli.Command{
	Name:      "rename",
	Usage:     "rename a context",
	ArgsUsage: "<old-name> <new-name>",
	Action:    renameContext,
}

func listContexts(_ context.Context, c *cli.Command) error {
	contexts, err := config.LoadContexts()
	if err != nil {
		return err
	}

	if len(contexts.Contexts) == 0 {
		fmt.Println("No contexts found. Run 'woodpecker-cli setup' to create one.")
		return nil
	}

	names := make([]string, 0, len(contexts.Contexts))
	for name := range contexts.Contexts {
		names = append(names, name)
	}
	sort.Strings(names)

	items := make([]config.Context, 0, len(names))
	for _, name := range names {
		items = append(items, contexts.Contexts[name])
	}

	r := output.NewRenderer(os.Stdout)
	r.Register("table", output.NewTableFormatter(
		[]string{"Name (selected)", "Server URL"},
		output.WithFieldFn("Name", func(obj any) string {
			ctx, ok := obj.(config.Context)
			if !ok {
				return "???"
			}
			if contexts.CurrentContext == ctx.Name {
				return ctx.Name + " *"
			}
			return ctx.Name
		}),
		output.WithFieldAlias("ServerURL", "Server URL"),
		output.WithFieldAlias("LogLevel", "Log Level"),
		output.WithFieldAlias("Name", "Name (selected)"),
		output.WithNoHeader(c.Bool("output-no-headers")),
	))
	return r.Render(c.String("output"), items, "table", "go-template", "go-format")
}

func useContext(_ context.Context, c *cli.Command) error {
	contextName := c.Args().First()
	if contextName == "" {
		return fmt.Errorf("context name is required")
	}

	err := config.SetCurrentContext(contextName)
	if err != nil {
		return err
	}

	log.Info().Msgf("Switched to context '%s'", contextName)
	return nil
}

func deleteContext(_ context.Context, c *cli.Command) error {
	contextName := c.Args().First()
	if contextName == "" {
		return fmt.Errorf("context name is required")
	}

	err := config.DeleteContext(c, contextName)
	if err != nil {
		return err
	}

	log.Info().Msgf("Context '%s' deleted", contextName)
	return nil
}

func renameContext(_ context.Context, c *cli.Command) error {
	if c.Args().Len() < 2 { //nolint:mnd // min args
		return fmt.Errorf("both old name and new name are required")
	}

	oldName := c.Args().Get(0)
	newName := c.Args().Get(1)

	err := config.RenameContext(oldName, newName)
	if err != nil {
		return err
	}

	log.Info().Msgf("Context renamed from '%s' to '%s'", oldName, newName)
	return nil
}
