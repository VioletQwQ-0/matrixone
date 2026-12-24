// Copyright 2026 Matrix Origin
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

package embed

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBoundedPickSameTransactionClone(t *testing.T) {
	RunSingleCNBaseClusterTests(t, func(c Cluster) {
		cn, err := c.GetCNService(0)
		require.NoError(t, err)
		db := recoverySQLClient(t, cn)
		defer db.Close()
		conn, err := db.Conn(t.Context())
		require.NoError(t, err)
		defer conn.Close()

		const schema = "pick_same_tx_embed"
		const parent = schema + ".parent"
		const window = " between snapshot pick_same_tx_embed_lo and pick_same_tx_embed_hi"
		run := func(t *testing.T, statements ...string) {
			t.Helper()
			for _, stmt := range statements {
				_, err := conn.ExecContext(t.Context(), stmt)
				require.NoError(t, err, stmt)
			}
		}
		check := func(t *testing.T, table, want string) {
			t.Helper()
			rows, err := conn.QueryContext(t.Context(), "select k,v from "+table+" order by k")
			require.NoError(t, err, table)
			defer rows.Close()
			var got []string
			for rows.Next() {
				var k int
				var v string
				require.NoError(t, rows.Scan(&k, &v))
				got = append(got, fmt.Sprintf("%d:%s", k, v))
			}
			require.NoError(t, rows.Err())
			require.Equal(t, want, strings.Join(got, ","), table)
		}
		fixture := func(t *testing.T, otherSchemas ...string) {
			t.Helper()
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 15*time.Second)
				defer cancel()
				stmts := make([]string, 0, 4+len(otherSchemas))
				stmts = append(stmts, "rollback", "drop snapshot if exists pick_same_tx_embed_hi",
					"drop snapshot if exists pick_same_tx_embed_lo")
				for _, name := range append(otherSchemas, schema) {
					stmts = append(stmts, "drop database if exists "+name)
				}
				for _, stmt := range stmts {
					_, err := conn.ExecContext(ctx, stmt)
					assert.NoError(t, err, stmt)
				}
			})
			run(t, "create database "+schema)
		}

		for _, tc := range []struct {
			name, typ, first, second, replacement, before, after string
			database, createInTxn, cloneAfterCommit              bool
		}{
			{name: "table_int", typ: "int", first: "10", second: "20", replacement: "52", before: "1:10,2:20", after: "1:52,2:20"},
			{name: "table_array", typ: "vecf32(2)", first: "'[10,11]'", second: "'[20,21]'", replacement: "'[52,53]'", before: "1:[10, 11],2:[20, 21]", after: "1:[52, 53],2:[20, 21]"},
			{name: "database_int", typ: "int", first: "10", second: "20", replacement: "52", before: "1:10,2:20", after: "1:52,2:20", database: true},
			{name: "database_array", typ: "vecf32(2)", first: "'[10,11]'", second: "'[20,21]'", replacement: "'[52,53]'", before: "1:[10, 11],2:[20, 21]", after: "1:[52, 53],2:[20, 21]", database: true},
			{name: "parent_created_in_txn", typ: "int", first: "10", second: "20", replacement: "52", before: "1:10,2:20", after: "1:52,2:20", createInTxn: true},
			{name: "database_parent_created_in_txn", typ: "int", first: "10", second: "20", replacement: "52", before: "1:10,2:20", after: "1:52,2:20", createInTxn: true, database: true},
			{name: "committed_before_clone", typ: "int", first: "10", second: "20", replacement: "52", before: "1:10,2:20", after: "1:52,2:20", cloneAfterCommit: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				modes := []string{"", " when conflict fail", " when conflict skip", " when conflict accept"}
				var children, clones, databases []string
				for i := range modes {
					name := fmt.Sprintf("%s_child_%d", schema, i)
					if tc.database {
						children = append(children, name+".parent")
						databases = append(databases, name)
						clones = append(clones, "data branch create database "+name+" from "+schema)
					} else {
						dst := schema + "." + name
						children = append(children, dst)
						clones = append(clones, "data branch create table "+dst+" from "+parent)
					}
				}
				fixture(t, databases...)
				create := "create table " + parent + "(k int primary key,v " + tc.typ + ")"
				if tc.createInTxn {
					run(t, "begin", create)
				} else {
					run(t, create, "begin")
				}
				run(t, "insert into "+parent+" values(1,"+tc.first+"),(2,"+tc.second+")")
				if tc.cloneAfterCommit {
					run(t, "commit")
				}
				run(t, clones...)
				if !tc.cloneAfterCommit {
					run(t, "commit")
				}
				run(t, "create snapshot pick_same_tx_embed_lo for account sys",
					"update "+parent+" set v="+tc.replacement+" where k=1",
					"create snapshot pick_same_tx_embed_hi for account sys")
				for i, dst := range children {
					check(t, dst, tc.before)
					run(t, "data branch pick "+parent+" into "+dst+window+modes[i])
					check(t, dst, tc.after)
				}
			})
		}

		t.Run("commit_divergence_and_post_commit_writes", func(t *testing.T) {
			fixture(t)
			const child = schema + ".child"
			run(t, "create table "+parent+"(k int primary key,v int)",
				"insert into "+parent+" values (3,5),(9,9),(10,10)",
				"begin",
				"insert into "+parent+" values (1,10),(2,20),(4,40),(5,50),(8,80),(11,110),(13,130),(14,140)",
				"update "+parent+" set v=90 where k=9",
				"delete from "+parent+" where k=10",
				"data branch create table "+child+" from "+parent,
				"update "+child+" set v=99 where k in (1,3,13)",
				"delete from "+child+" where k in (2,14)",
				"insert into "+child+" values (6,66)",
				"update "+parent+" set v=77 where k=8",
				"commit",
				"update "+child+" set v=44 where k=4",
				"delete from "+child+" where k=5",
				"insert into "+child+" values (7,77)",
				"create snapshot pick_same_tx_embed_lo for account sys",
				"update "+parent+" set v=v+1 where k in (1,2,3,4,5,8,9)",
				"insert into "+parent+" values (6,60),(7,70),(10,100),(12,120)",
				"delete from "+parent+" where k in (11,13,14)",
				"create snapshot pick_same_tx_embed_hi for account sys",
				"update "+parent+" set v=1234 where k=9")
			const pick = "data branch pick " + parent + " into " + child + window
			const before = "1:99,3:99,4:44,6:66,7:77,8:80,9:90,11:110,13:99"
			for _, key := range []int{1, 2, 3, 4, 5, 6, 7, 8, 13, 14} {
				_, err := conn.ExecContext(t.Context(), fmt.Sprintf("%s keys(%d) when conflict fail", pick, key))
				var dbErr *mysql.MySQLError
				require.ErrorAs(t, err, &dbErr)
				require.Contains(t, dbErr.Message, fmt.Sprintf("conflict: parent INSERT and child INSERT on pk(%d)", key))
			}
			_, err := conn.ExecContext(t.Context(), pick)
			require.ErrorContains(t, err, "conflict: parent INSERT and child INSERT")
			check(t, child, before)
			run(t, pick+" when conflict skip")
			check(t, child, "1:99,3:99,4:44,6:66,7:77,8:80,9:91,10:100,12:120,13:99")
			run(t, pick+" keys(1,2,3,4,5,6,7,8,13,14) when conflict accept")
			check(t, child, "1:11,2:21,3:6,4:41,5:51,6:60,7:70,8:78,9:91,10:100,12:120")
		})
	})
}
