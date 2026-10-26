package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/syncer"
)

// runInit writes a .course.yml and content directories. Given a course URL
// that CANVAS_TOKEN can read, it also pulls the course's existing content;
// otherwise it leaves an empty scaffold to be filled in by a later pull.
func runInit(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	var root string
	var force bool
	fs.StringVar(&root, "C", ".", "")
	fs.BoolVar(&force, "force", false, "")
	fs.BoolVar(&force, "f", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("init takes at most one course URL")
	}

	cfgFile := filepath.Join(root, course.File)
	if _, err := os.Stat(cfgFile); err == nil && !force {
		return fmt.Errorf("%s already exists (use -force to overwrite it)", cfgFile)
	}

	baseURL, courseID := "https://canvas.example.edu", "REPLACE-with-course-id"
	var client *canvas.Client
	var name string
	if fs.NArg() == 1 {
		var err error
		if baseURL, courseID, err = course.ParseURL(fs.Arg(0)); err != nil {
			return err
		}
		if token := os.Getenv("CANVAS_TOKEN"); token == "" {
			fmt.Fprintln(out, "CANVAS_TOKEN is not set; not importing existing content")
		} else {
			c := canvas.New(baseURL, token)
			obj, err := c.Get(ctx, "/api/v1/courses/"+url.PathEscape(courseID))
			if err != nil {
				fmt.Fprintf(out, "cannot read course %s, not importing existing content: %v\n", courseID, err)
			} else {
				client = c
				name, _ = obj["name"].(string)
			}
		}
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(cfgFile, course.Template(baseURL, courseID, name), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(out, "wrote", cfgFile)

	cfg, err := course.Load(cfgFile)
	if err != nil {
		return err
	}
	targets, err := cfg.Targets()
	if err != nil {
		return err
	}
	for _, t := range targets {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(t.Dir)), 0o755); err != nil {
			return err
		}
	}
	if client == nil {
		return nil
	}

	s, err := syncer.New(client, courseID, root, targets, out)
	if err != nil {
		return err
	}
	return s.Pull(ctx, nil)
}
