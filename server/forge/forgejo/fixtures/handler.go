// Copyright 2024 Woodpecker Authors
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

package fixtures

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Handler returns an http.Handler that is capable of handling a variety of mock
// Forgejo requests and returning mock responses.
func Handler() http.Handler {
	gin.SetMode(gin.TestMode)

	e := gin.New()
	e.GET("/api/v1/repos/:owner/:name", getRepo)
	e.GET("/api/v1/repositories/:id", getRepoByID)
	e.GET("/api/v1/repos/:owner/:name/raw/:file", getRepoFile)
	e.POST("/api/v1/repos/:owner/:name/hooks", createRepoHook)
	e.GET("/api/v1/repos/:owner/:name/hooks", listRepoHooks)
	e.DELETE("/api/v1/repos/:owner/:name/hooks/:id", deleteRepoHook)
	e.POST("/api/v1/repos/:owner/:name/statuses/:commit", createRepoCommitStatus)
	e.GET("/api/v1/repos/:owner/:name/pulls", listRepoPulls)
	e.GET("/api/v1/repos/:owner/:name/pulls/:index/files", getPRFiles)
	e.GET("/api/v1/repos/:owner/:name/tags", listRepoTags)
	e.GET("/api/v1/repos/:owner/:name/tags/:tag", getRepoTag)
	e.GET("/api/v1/repos/:owner/:name/git/commits/:sha", getRepoCommit)
	e.GET("/api/v1/user/repos", getUserRepos)
	e.GET("/api/v1/version", getVersion)

	return e
}

func listRepoTags(c *gin.Context) {
	c.String(http.StatusOK, repoTagsPayload)
}

func getRepoTag(c *gin.Context) {
	switch c.Param("tag") {
	case "v1.0.0":
		c.String(http.StatusOK, repoTagPayload)
	default:
		c.String(http.StatusNotFound, "")
	}
}

func getRepoCommit(c *gin.Context) {
	switch c.Param("sha") {
	case "tag-sha", "commit-sha":
		c.String(http.StatusOK, fmt.Sprintf(repoCommitPayload, c.Param("sha"), c.Param("sha")))
	default:
		c.String(http.StatusNotFound, "")
	}
}

func listRepoHooks(c *gin.Context) {
	page := c.Query("page")
	if page != "" && page != "1" {
		c.String(http.StatusOK, "[]")
	} else {
		c.String(http.StatusOK, listRepoHookPayloads)
	}
}

func getRepo(c *gin.Context) {
	switch c.Param("name") {
	case "repo_not_found":
		c.String(http.StatusNotFound, "")
	default:
		c.String(http.StatusOK, repoPayload)
	}
}

func getRepoByID(c *gin.Context) {
	switch c.Param("id") {
	case "repo_not_found":
		c.String(http.StatusNotFound, "")
	default:
		c.String(http.StatusOK, repoPayload)
	}
}

func createRepoCommitStatus(c *gin.Context) {
	if c.Param("commit") == "v1.0.0" || c.Param("commit") == "9ecad50" {
		c.String(http.StatusOK, repoPayload)
	}
	c.String(http.StatusNotFound, "")
}

func getRepoFile(c *gin.Context) {
	file := c.Param("file")
	ref := c.Query("ref")

	if file == "file_not_found" {
		c.String(http.StatusNotFound, "")
	}
	if ref == "v1.0.0" || ref == "9ecad50" {
		c.String(http.StatusOK, repoFilePayload)
	}
	c.String(http.StatusNotFound, "")
}

func createRepoHook(c *gin.Context) {
	in := struct {
		Type string `json:"type"`
		Conf struct {
			Type string `json:"content_type"`
			URL  string `json:"url"`
		} `json:"config"`
	}{}
	_ = c.BindJSON(&in)
	if in.Type != "forgejo" ||
		in.Conf.Type != "json" ||
		in.Conf.URL != "http://localhost" {
		c.String(http.StatusInternalServerError, "")
		return
	}

	c.String(http.StatusOK, "{}")
}

func deleteRepoHook(c *gin.Context) {
	c.String(http.StatusOK, "{}")
}

func getUserRepos(c *gin.Context) {
	switch c.Request.Header.Get("Authorization") {
	case "token repos_not_found":
		c.String(http.StatusNotFound, "")
	default:
		page := c.Query("page")
		if page != "" && page != "1" {
			c.String(http.StatusOK, "[]")
		} else {
			c.String(http.StatusOK, userRepoPayload)
		}
	}
}

func getVersion(c *gin.Context) {
	c.JSON(http.StatusOK, map[string]any{"version": "1.18.0"})
}

// getPRFiles serves the changed files over several pages. The rename on the
// first page gives more file names than files, the later pages have none.
func getPRFiles(c *gin.Context) {
	switch c.Query("page") {
	case "1":
		c.String(http.StatusOK, prFilesPayload)
	case "2":
		c.String(http.StatusOK, `[{"filename": "a.go", "status": "added"}, {"filename": "b.go", "status": "modified"}]`)
	case "3":
		c.String(http.StatusOK, `[{"filename": "c.go", "status": "deleted"}]`)
	default:
		c.String(http.StatusOK, "[]")
	}
}

func listRepoPulls(c *gin.Context) {
	// Repositories without commits answer with an empty list and status code 404
	if c.Param("name") == "repo_without_commits" {
		c.String(http.StatusNotFound, "[]")
		return
	}
	c.String(http.StatusOK, listRepoPullsPayload)
}

const listRepoHookPayloads = `
[
	{
		"id": 1,
		"type": "forgejo",
		"config": {
			"content_type": "json",
			"url": "http:\/\/localhost\/hook?access_token=1234567890"
		}
	}
]
`

const repoPayload = `
{
	"id": 5,
	"owner": {
		"login": "test_name",
		"email": "octocat@github.com",
		"avatar_url": "https:\/\/secure.gravatar.com\/avatar\/8c58a0be77ee441bb8f8595b7f1b4e87"
	},
	"full_name": "test_name\/repo_name",
	"private": true,
	"html_url": "http:\/\/localhost\/test_name\/repo_name",
	"clone_url": "http:\/\/localhost\/test_name\/repo_name.git",
	"permissions": {
		"admin": true,
		"push": true,
		"pull": true
	}
}
`

const repoFilePayload = `{ platform: linux/amd64 }`

const listRepoPullsPayload = `
[
	{
		"id": 1,
		"number": 1,
		"title": "add feature X",
		"state": "open"
	}
]
`

const userRepoPayload = `
[
	{
		"id": 5,
		"owner": {
			"login": "test_name",
			"email": "octocat@github.com",
			"avatar_url": "https:\/\/secure.gravatar.com\/avatar\/8c58a0be77ee441bb8f8595b7f1b4e87"
		},
		"full_name": "test_name\/repo_name",
		"private": true,
		"html_url": "http:\/\/localhost\/test_name\/repo_name",
		"clone_url": "http:\/\/localhost\/test_name\/repo_name.git",
		"permissions": {
			"admin": true,
			"push": true,
			"pull": true
		}
	}
]
`

const prFilesPayload = `
[
	{
		"filename": "README.md",
		"previous_filename": "src/old.go",
		"status": "renamed",
		"additions": 2,
		"deletions": 0,
		"changes": 2,
		"html_url": "http://localhost/username/repo/src/commit/e79e4b0e8d9dd6f72b70e776c3317db7c19ca0fd/README.md",
		"contents_url": "http://localhost:3000/api/v1/repos/username/repo/contents/README.md?ref=e79e4b0e8d9dd6f72b70e776c3317db7c19ca0fd",
		"raw_url": "http://localhost/username/repo/raw/commit/e79e4b0e8d9dd6f72b70e776c3317db7c19ca0fd/README.md"
	},
	{
		"filename": "CHANGELOG.md",
		"status": "changed"
	}
]
`

const repoTagsPayload = `
[
	{
		"name": "v1.0.0",
		"id": "tag-object-sha",
		"commit": {
			"url": "http://localhost/api/v1/repos/test_name/repo_name/git/commits/tag-sha",
			"sha": "tag-sha",
			"created": "2026-08-06T12:00:00Z"
		}
	}
]
`

const repoTagPayload = `
{
	"name": "v1.0.0",
	"id": "tag-object-sha",
	"commit": {
		"url": "http://localhost/api/v1/repos/test_name/repo_name/git/commits/tag-sha",
		"sha": "tag-sha",
		"created": "2026-08-06T12:00:00Z"
	}
}
`

const repoCommitPayload = `
{
	"sha": "%s",
	"html_url": "http://localhost/test_name/repo_name/commit/%s",
	"commit": {
		"message": "test commit"
	}
}
`
