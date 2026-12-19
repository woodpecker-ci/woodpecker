// Copyright 2026 Woodpecker Authors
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

package migration

import (
	"src.techknowlogick.com/xormigrate"
	"xorm.io/xorm"
	"xorm.io/xorm/schemas"
)

var widenPipelineErrorsColumn = xormigrate.Migration{
	ID: "widen-pipeline-errors-column",
	MigrateSession: func(sess *xorm.Session) error {
		switch sess.Engine().Dialect().URI().DBType {
		case schemas.MYSQL:
			// MySQL/MariaDB created `errors` as TEXT (64 KiB), but the serialized
			// non-blocking linter warnings of a pipeline can exceed that.
			_, err := sess.Exec("ALTER TABLE pipelines MODIFY COLUMN errors LONGTEXT")
			return err
		default:
			// sqlite and postgres do not limit text columns by size
			return nil
		}
	},
}
