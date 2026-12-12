// Copyright © 2023 Ory Corp
// SPDX-License-Identifier: Apache-2.0

package relationtuple

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/ory/keto/cmd/client/clienttest"
	"github.com/ory/keto/internal/namespace"
	"github.com/ory/keto/ketoapi"
)

func TestDeleteCmd(t *testing.T) {
	nspace := &namespace.Namespace{Name: t.Name()}
	nspaceUser := &namespace.Namespace{Name: "User"}

	newCmd := func() *cobra.Command {
		cmd := &cobra.Command{
			Use: "keto",
		}
		RegisterCommandsRecursive(cmd)
		return cmd
	}

	otherNspace := &namespace.Namespace{Name: "other"}
	ts := clienttest.NewTestServer(t, []*namespace.Namespace{nspace, nspaceUser, otherNspace}, newCmd)

	// createTuple is a helper that creates a tuple via the create command so we can then delete it.
	createTuple := func(t *testing.T, tuple *ketoapi.RelationTuple) {
		t.Helper()
		tmpFile := filepath.Join(t.TempDir(), "tuple.json")
		data, err := json.Marshal(tuple)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(tmpFile, data, 0o600))
		ts.Cmd.ExecNoErr(t, "relation-tuple", "create", "-f="+tmpFile)
	}

	type getTuple func() *ketoapi.RelationTuple

	fns := map[string]getTuple{
		"subjectID": func() *ketoapi.RelationTuple {
			return clienttest.RandomTupleWithSubjectID(nspace.Name)
		},
		"subjectSet": func() *ketoapi.RelationTuple {
			return clienttest.RandomTupleWithSubjectSet(nspace.Name, nspaceUser.Name)
		},
	}

	for name, makeTuple := range fns {
		t.Run("case="+name, func(t *testing.T) {
			t.Run("case=deletes single tuple from file", func(t *testing.T) {
				tuple := makeTuple()
				createTuple(t, tuple)

				tmpFile := filepath.Join(t.TempDir(), "tuple.json")
				data, err := json.Marshal(tuple)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(tmpFile, data, 0o600))

				stdOut := ts.Cmd.ExecNoErr(t, "relation-tuple", "delete", "-f="+tmpFile)
				require.Equal(t, renderTable(NewAPICollection([]*ketoapi.RelationTuple{tuple})), stdOut)

				// assert that the tuple is gone
				res := ts.Cmd.ExecNoErr(t, "relation-tuple", "get", "--namespace", tuple.Namespace, "--object", tuple.Object)
				require.Equal(t, renderTable(&responseOutput{
					RelationTuples: NewAPICollection(nil),
					IsLastPage:     true,
				}), res)
			})

			t.Run("case=deletes tuples from stdin", func(t *testing.T) {
				tuple := makeTuple()
				createTuple(t, tuple)

				data, err := json.Marshal(tuple)
				require.NoError(t, err)

				stdOut, stdErr, err := ts.Cmd.Exec(bytes.NewReader(data), "relation-tuple", "delete", "-f=-")
				require.NoError(t, err)
				require.Empty(t, stdErr)
				require.Equal(t, renderTable(NewAPICollection([]*ketoapi.RelationTuple{tuple})), stdOut)
			})

			t.Run("case=deletes tuples from directory", func(t *testing.T) {
				dir := t.TempDir()

				tuple1 := makeTuple()
				tuple2 := makeTuple()
				createTuple(t, tuple1)
				createTuple(t, tuple2)

				data1, err := json.Marshal(tuple1)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "tuple1.json"), data1, 0o600))

				data2, err := json.Marshal(tuple2)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "tuple2.json"), data2, 0o600))

				stdOut := ts.Cmd.ExecNoErr(t, "relation-tuple", "delete", "-f="+dir)
				require.Equal(t, renderTable(NewAPICollection([]*ketoapi.RelationTuple{tuple1, tuple2})), stdOut)
			})

			t.Run("case=deletes inline tuple", func(t *testing.T) {
				tuple := makeTuple()
				createTuple(t, tuple)

				subject := ""
				if tuple.SubjectID != nil {
					subject = *tuple.SubjectID
				} else {
					subject = tuple.SubjectSet.String()
				}

				stdOut := ts.Cmd.ExecNoErr(t, "relation-tuple", "delete", subject, tuple.Relation, tuple.Namespace+":"+tuple.Object)
				require.Equal(t, renderTable(NewAPICollection([]*ketoapi.RelationTuple{tuple})), stdOut)
			})
		})
	}

	t.Run("case=fails on invalid JSON", func(t *testing.T) {
		tmpFile := filepath.Join(t.TempDir(), "invalid.json")
		require.NoError(t, os.WriteFile(tmpFile, []byte("not valid json"), 0o600))

		_, stdErr, err := ts.Cmd.Exec(nil, "relation-tuple", "delete", "-f="+tmpFile)
		require.Error(t, err)
		require.Contains(t, stdErr, "could not decode")
	})

	t.Run("case=fails on nonexistent file", func(t *testing.T) {
		stdErr := ts.Cmd.ExecExpectedErr(t, "relation-tuple", "delete", "-f=/nonexistent/file.json")
		require.Contains(t, stdErr, "error getting stats")
	})

	t.Run("case=fails on json file arguments without -f", func(t *testing.T) {
		_, stdErr, err := ts.Cmd.Exec(nil, "relation-tuple", "delete", "file1.json", "file2.json")
		require.Error(t, err)
		require.NotEmpty(t, stdErr)
	})

	t.Run("case=missing colon between ns and obj", func(t *testing.T) {
		_, stdErr, err := ts.Cmd.Exec(nil, "relation-tuple", "delete", "sns:so1", "rel", "nsobj")
		require.Error(t, err)
		require.Contains(t, stdErr, "expected <object_namespace>:<object_id> format, got \"nsobj\"")
	})

	t.Run("case=handles JSON with leading whitespace and BOM", func(t *testing.T) {
		// Test with various prefixes: whitespace, BOM, and combination
		prefixes := [][]byte{
			{'\n', '\n', ' ', ' ', '\t'},
			{0xEF, 0xBB, 0xBF},
			{0xEF, 0xBB, 0xBF, '\n', ' ', ' '},
		}

		for _, prefix := range prefixes {
			// Test single tuple
			tuple := clienttest.RandomTupleWithSubjectID(nspace.Name)
			createTuple(t, tuple)

			tmpFile := filepath.Join(t.TempDir(), "tuple.json")
			data, err := json.Marshal(tuple)
			require.NoError(t, err)
			dataWithPrefix := append(prefix, data...)
			require.NoError(t, os.WriteFile(tmpFile, dataWithPrefix, 0o600))

			stdOut := ts.Cmd.ExecNoErr(t, "relation-tuple", "delete", "-f="+tmpFile)
			require.Equal(t, renderTable(NewAPICollection([]*ketoapi.RelationTuple{tuple})), stdOut)

			// Test array
			tuple1 := clienttest.RandomTupleWithSubjectID(nspace.Name)
			tuple2 := clienttest.RandomTupleWithSubjectID(nspace.Name)
			createTuple(t, tuple1)
			createTuple(t, tuple2)

			tmpFile2 := filepath.Join(t.TempDir(), "tuples.json")
			data2, err := json.Marshal([]*ketoapi.RelationTuple{tuple1, tuple2})
			require.NoError(t, err)
			dataWithPrefix2 := append(prefix, data2...)
			require.NoError(t, os.WriteFile(tmpFile2, dataWithPrefix2, 0o600))

			stdOut2 := ts.Cmd.ExecNoErr(t, "relation-tuple", "delete", "-f="+tmpFile2)
			require.Equal(t, renderTable(NewAPICollection([]*ketoapi.RelationTuple{tuple1, tuple2})), stdOut2)
		}
	})
}

func TestReadTuplesFromDir(t *testing.T) {
	writeTuple := func(t *testing.T, dir string, name string) *ketoapi.RelationTuple {
		t.Helper()
		tuple := clienttest.RandomTupleWithSubjectID(t.Name())
		data, err := json.Marshal(tuple)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o600))
		return tuple
	}

	mkdirs := func(t *testing.T, root string, depth int) string {
		t.Helper()
		dir := root
		for i := range depth {
			dir = filepath.Join(dir, fmt.Sprintf("d%d", i))
		}
		require.NoError(t, os.MkdirAll(dir, 0o750))
		return dir
	}

	t.Run("case=succeeds at MaxDirDepth nested directories", func(t *testing.T) {
		root := t.TempDir()
		deepest := mkdirs(t, root, MaxDirDepth)

		// Place a file inside the second-to-last directory so its
		// path-component depth equals MaxDirDepth.
		tuple := writeTuple(t, filepath.Dir(deepest), "tuple.json")

		tuples, err := readTuplesFromDir(&cobra.Command{}, root, decodeTuples)
		require.NoError(t, err)
		require.Equal(t, []*ketoapi.RelationTuple{tuple}, tuples)
	})

	t.Run("case=fails at MaxDirDepth+1 nested directories", func(t *testing.T) {
		root := t.TempDir()
		mkdirs(t, root, MaxDirDepth+1)

		_, err := readTuplesFromDir(&cobra.Command{}, root, decodeTuples)
		require.ErrorContains(t, err, "maximum directory depth")
	})

	t.Run("case=skips files that are not valid relation tuples", func(t *testing.T) {
		root := t.TempDir()
		tuple := writeTuple(t, root, "tuple.json")
		invalid := filepath.Join(root, "README.md")
		require.NoError(t, os.WriteFile(invalid, []byte("not json"), 0o600))

		var stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetErr(&stderr)

		tuples, err := readTuplesFromDir(cmd, root, decodeTuples)
		require.NoError(t, err)
		require.Equal(t, []*ketoapi.RelationTuple{tuple}, tuples)
		require.Contains(t, stderr.String(), "Warning: skipping file: "+invalid)
	})

	t.Run("case=fails when no file in the directory is valid", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("not json"), 0o600))

		_, err := readTuplesFromDir(&cobra.Command{}, root, decodeTuples)
		require.EqualError(t, err, "no valid relation tuple files found in "+root)
	})

	t.Run("case=an empty directory returns no tuples and no error", func(t *testing.T) {
		root := t.TempDir()

		tuples, err := readTuplesFromDir(&cobra.Command{}, root, decodeTuples)
		require.NoError(t, err)
		require.Empty(t, tuples)
	})

	t.Run("case=fails when a file cannot be read", func(t *testing.T) {
		root := t.TempDir()
		writeTuple(t, root, "tuple.json")

		// A decoder that fails while reading the file, not while parsing its
		// content. The read failure is fatal.
		readErr := func(r io.Reader) ([]*ketoapi.RelationTuple, error) {
			return nil, &readError{err: fmt.Errorf("reading input: %w", errors.New("I/O error"))}
		}

		_, err := readTuplesFromDir(&cobra.Command{}, root, readErr)
		require.Error(t, err)
		require.ErrorContains(t, err, "reading input")
	})

	t.Run("case=skips a file whose content contains the words reading input", func(t *testing.T) {
		root := t.TempDir()
		tuple := writeTuple(t, root, "tuple.json")

		// The content mentions "reading input", but the file is readable. The
		// content error must stay skippable.
		invalid := filepath.Join(root, "README.md")
		require.NoError(t, os.WriteFile(invalid, []byte("not json"), 0o600))

		var stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetErr(&stderr)

		tuples, err := readTuplesFromDir(cmd, root, decodeTuples)
		require.NoError(t, err)
		require.Equal(t, []*ketoapi.RelationTuple{tuple}, tuples)
		require.Contains(t, stderr.String(), "Warning: skipping file: "+invalid)
	})

	t.Run("case=fails when a file cannot be opened", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("file permissions do not restrict reads on Windows")
		}
		if os.Geteuid() == 0 {
			t.Skip("the root user can read any file")
		}

		root := t.TempDir()
		writeTuple(t, root, "tuple.json")

		unreadable := filepath.Join(root, "unreadable.json")
		require.NoError(t, os.WriteFile(unreadable, []byte("{}"), 0o600))
		require.NoError(t, os.Chmod(unreadable, 0o000))
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

		var stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetErr(&stderr)

		// A file that cannot be opened is fatal, even when other files are
		// valid. The import must not report success.
		tuples, err := readTuplesFromDir(cmd, root, decodeTuples)
		require.Error(t, err)
		require.ErrorContains(t, err, "opening file")
		require.ErrorContains(t, err, unreadable)
		require.Empty(t, tuples)
		require.NotContains(t, stderr.String(), "Warning: skipping file")
	})
}

func TestReadTuplesFromPathWithInvalidFile(t *testing.T) {
	t.Run("case=an explicitly named invalid file is an error", func(t *testing.T) {
		root := t.TempDir()
		invalid := filepath.Join(root, "broken.json")
		require.NoError(t, os.WriteFile(invalid, []byte("not json"), 0o600))

		_, err := readTuplesFromPath(&cobra.Command{}, invalid, 0, decodeTuples)
		require.ErrorContains(t, err, invalid+": could not decode")
	})
}
