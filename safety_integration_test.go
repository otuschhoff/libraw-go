//go:build integration

// SPDX-License-Identifier: LGPL-2.1-only

package libraw

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReferenceCooperativeCancellation(t *testing.T) {
	var manifest struct{ Fixtures []struct{ ID string } }
	readJSON(t, "testdata/fixtures.json", &manifest)
	dir := os.Getenv("ORF_FIXTURE_DIR")
	if dir == "" {
		dir = ".cache/fixtures"
	}
	for _, fixture := range manifest.Fixtures {
		t.Run(fixture.ID, func(t *testing.T) {
			//nolint:gosec // integration test opens verified local fixture ORF
			input, err := os.Open(filepath.Join(dir, fixture.ID+".orf"))
			if err != nil {
				t.Fatal(err)
			}
			defer mustClose(t, input)
			info, err := input.Stat()
			if err != nil {
				t.Fatal(err)
			}
			budget := testBudget(t, 256<<20)
			cancelDuring(t, 20, func(ctx context.Context) error {
				file, err := Open(ctx, input, info.Size(), OpenOptions{Budget: budget})
				if file != nil {
					mustClose(t, file)
					return errors.New("partial File returned")
				}
				return err
			}, func() bool { return budgetUsed(budget) > 0 })
			if budgetUsed(budget) != 0 {
				t.Fatal("canceled reference parse leaked")
			}
			file, err := Open(context.Background(), input, info.Size(), OpenOptions{Budget: budget})
			if err != nil {
				t.Fatal(err)
			}
			defer mustClose(t, file)
			base := budgetUsed(budget)
			cancelDuring(t, 50, func(ctx context.Context) error {
				raw, err := file.DecodeRaw(ctx)
				if raw != nil {
					mustClose(t, raw)
					return errors.New("partial RAW returned")
				}
				return err
			}, func() bool { return budgetUsed(budget) > base })
			if budgetUsed(budget) != base {
				t.Fatal("canceled reference decode leaked")
			}
			raw, err := file.DecodeRaw(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer mustClose(t, raw)
			base = budgetUsed(budget)
			cancelDuring(t, 50, func(ctx context.Context) error {
				out, err := Render(ctx, raw, RenderOptions{AllowEstimatedWhite: true})
				if out != nil {
					mustClose(t, out)
					return errors.New("partial rendered image returned")
				}
				return err
			}, func() bool { return budgetUsed(budget) > base })
			if budgetUsed(budget) != base {
				t.Fatal("canceled reference render leaked")
			}
		})
	}
}
