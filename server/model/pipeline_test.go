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

package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPipelineToAPIModel(t *testing.T) {
	tests := []struct {
		name             string
		pipeline         Pipeline
		wantTitle        string
		wantMessage      string
		wantSender       string
		wantIsPrerelease bool
	}{
		{
			name:        "cron uses cron name as message and sender",
			pipeline:    Pipeline{Event: EventCron, Cron: "nightly"},
			wantMessage: "nightly",
			wantSender:  "nightly",
		},
		{
			name:        "tag uses tag title in message",
			pipeline:    Pipeline{Event: EventTag, TagTitle: "v1.2.3"},
			wantMessage: "created tag v1.2.3",
		},
		{
			name:        "release without release object falls back to tag title",
			pipeline:    Pipeline{Event: EventRelease, TagTitle: "v2.0.0"},
			wantMessage: "created release v2.0.0",
		},
		{
			name: "release with release object uses release title and prerelease flag",
			pipeline: Pipeline{
				Event:    EventRelease,
				TagTitle: "v2.0.0",
				Release:  &Release{Title: "Release 2.0", IsPrerelease: true},
			},
			wantTitle:        "Release 2.0",
			wantMessage:      "created release Release 2.0",
			wantIsPrerelease: true,
		},
		{
			name:     "push leaves derived fields untouched",
			pipeline: Pipeline{Event: EventPush, Message: "fix bug"},
			// message is the stored commit message, not overwritten
			wantMessage: "fix bug",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.pipeline
			ap := p.ToAPIModel()
			assert.Equal(t, tt.wantTitle, ap.Title)
			assert.Equal(t, tt.wantMessage, ap.Message)
			assert.Equal(t, tt.wantSender, ap.Sender)
			assert.Equal(t, tt.wantIsPrerelease, ap.IsPrerelease)
		})
	}
}

func TestPipelineOptionsValidate(t *testing.T) {
	t.Parallel()

	assert.NoError(t, (&PipelineOptions{Branch: "main"}).Validate())
	assert.NoError(t, (&PipelineOptions{Tag: "v1.0.0"}).Validate())
	assert.NoError(t, (&PipelineOptions{SHA: "abc1234"}).Validate())
	assert.NoError(t, (&PipelineOptions{SHA: strings.Repeat("0123ABcd", 8)}).Validate())
	for _, sha := range []string{"abc123", "main", "pull/7/head", "abc1234/comments", strings.Repeat("a", 65)} {
		assert.Error(t, (&PipelineOptions{SHA: sha}).Validate(), sha)
	}

	assert.Error(t, (&PipelineOptions{}).Validate())
	assert.Error(t, (&PipelineOptions{Branch: "main", Tag: "v1"}).Validate())
	assert.Error(t, (&PipelineOptions{Branch: "main", SHA: "abc"}).Validate())
	assert.Error(t, (&PipelineOptions{Tag: "v1", SHA: "abc"}).Validate())
}
