package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const seededImageRepo = "jenktui-smoke-seeded"

// Everything that decides the state of a seeded Jenkins image. A new non-Go
// input has to be listed here, or a stale image keeps a valid tag.
var (
	seededImageFiles = []string{
		"dev/docker/Dockerfile",
		"dev/docker/.dockerignore",
		pluginsRelPath,
		noopSeedRelPath,
	}
	// Every file in these directories is an input.
	seededImageDirs = []string{"dev/docker/init.groovy.d"}
	// The seed and the builder. Their Go inputs, those of the repository
	// packages they import and the versions of the modules they use come from
	// go list, tests excluded.
	seededImageCommands = []string{"./dev/seed", "./dev/smoke"}
)

// seededImageTag names the seeded image built from the sources under repoRoot.
func seededImageTag(ctx context.Context, repoRoot string) (string, error) {
	hash, err := seededImageHash(ctx, repoRoot)
	if err != nil {
		return "", fmt.Errorf("hashing seeded image inputs: %w", err)
	}
	return seededImageRepo + ":" + hash, nil
}

func seededImageHash(ctx context.Context, repoRoot string) (string, error) {
	paths := slices.Clone(seededImageFiles)
	for _, dir := range seededImageDirs {
		found := len(paths)
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			paths = append(paths, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return "", err
		}
		if len(paths) == found {
			return "", fmt.Errorf("no input files in %s", dir)
		}
	}
	goFiles, modules, err := seededGoInputs(ctx, repoRoot)
	if err != nil {
		return "", err
	}
	paths = append(paths, goFiles...)
	slices.Sort(paths)

	hash := sha256.New()
	// Lengths keep bytes that move between a path and files from going unnoticed.
	add := func(name string, content []byte) {
		fmt.Fprintf(hash, "%d:%s%d:", len(name), name, len(content))
		hash.Write(content)
	}
	for _, path := range paths {
		content, err := os.ReadFile(filepath.Join(repoRoot, path))
		if err != nil {
			return "", err
		}
		// A CRLF checkout must give the same hash as an LF one.
		add(path, bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")))
	}

	for _, module := range modules {
		add("module", []byte(module))
	}

	return fmt.Sprintf("%x", hash.Sum(nil)[:8]), nil
}

type goModule struct {
	Path, Version string
	Main          bool
	Replace       *goModule
}

// seededGoInputs returns the repository files, relative to repoRoot, and the
// dependency modules that the seed and the builder compile.
func seededGoInputs(ctx context.Context, repoRoot string) (files, modules []string, err error) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, "go", append([]string{
		"list", "-mod=readonly", "-deps",
		"-json=Dir,Standard,Module,GoFiles,CgoFiles,SFiles,EmbedFiles",
	}, seededImageCommands...)...)
	cmd.Dir = root
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("go list: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	for decoder := json.NewDecoder(bytes.NewReader(out)); decoder.More(); {
		var pkg struct {
			Dir                                   string
			Standard                              bool
			Module                                *goModule
			GoFiles, CgoFiles, SFiles, EmbedFiles []string
		}
		if err := decoder.Decode(&pkg); err != nil {
			return nil, nil, fmt.Errorf("reading go list output: %w", err)
		}
		switch {
		case pkg.Standard:
		case !pkg.Module.Main:
			module, err := moduleInput(*pkg.Module)
			if err != nil {
				return nil, nil, err
			}
			modules = append(modules, module)
		default:
			for _, name := range slices.Concat(pkg.GoFiles, pkg.CgoFiles, pkg.SFiles, pkg.EmbedFiles) {
				rel, err := filepath.Rel(root, filepath.Join(pkg.Dir, name))
				if err != nil || !filepath.IsLocal(rel) {
					return nil, nil, fmt.Errorf("%s is outside the repository, so it cannot be hashed (is a go.work in use?)", pkg.Dir)
				}
				files = append(files, filepath.ToSlash(rel))
			}
		}
	}
	slices.Sort(modules)
	return files, slices.Compact(modules), nil
}

// moduleInput names the code that a dependency module contributes.
func moduleInput(module goModule) (string, error) {
	replace := module.Replace
	if replace == nil {
		return module.Path + "@" + module.Version, nil
	}
	if replace.Version == "" {
		return "", fmt.Errorf("module %s is replaced by the local directory %s, which cannot be hashed; remove the replace to build the image", module.Path, replace.Path)
	}
	return module.Path + " => " + replace.Path + "@" + replace.Version, nil
}
