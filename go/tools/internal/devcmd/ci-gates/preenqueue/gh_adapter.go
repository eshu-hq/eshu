// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

const (
	queueGraphQLQuery   = `query($owner:String!,$name:String!){repository(owner:$owner,name:$name){mergeQueue(branch:"main"){entries(first:100){pageInfo{hasNextPage} nodes{position headCommit{oid} pullRequest{number}}}}}}`
	threadsGraphQLQuery = `query($owner:String!,$name:String!,$pr:Int!){repository(owner:$owner,name:$name){pullRequest(number:$pr){reviewThreads(first:100){totalCount pageInfo{hasNextPage} nodes{isResolved}}}}}`
)

type execGHClient struct {
	bin string
	dir string
}

func (c *execGHClient) bindDefaultDir(dir string) {
	if c.dir == "" {
		c.dir = dir
	}
}

func unmarshalJSONObject(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("expected JSON object")
	}
	return json.Unmarshal(trimmed, dst)
}

func (c *execGHClient) run(args ...string) ([]byte, []byte, int, error) {
	// #nosec G204 -- c.bin is "gh" or test override GH; args are read-only subcommands.
	cmd := exec.Command(c.bin, args...)
	if c.dir != "" {
		cmd.Dir = c.dir
		cmd.Env = stripAmbientGitEnv(os.Environ())
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), stderr.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.Bytes(), stderr.Bytes(), exitErr.ExitCode(), err
	}
	errBytes := stderr.Bytes()
	if len(bytes.TrimSpace(errBytes)) == 0 {
		errBytes = []byte(err.Error())
	}
	return stdout.Bytes(), errBytes, 1, err
}

func (c *execGHClient) RepoSlug() (string, error) {
	out, _, _, err := c.run("repo", "view", "--json", "nameWithOwner")
	if err != nil {
		return "", err
	}
	var resp struct {
		NameWithOwner string `json:"nameWithOwner"`
	}
	if err := unmarshalJSONObject(out, &resp); err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.NameWithOwner), nil
}

func (c *execGHClient) ViewPR(repo string, pr int) (*PRInfo, error) {
	out, _, _, err := c.run("pr", "view", strconv.Itoa(pr), "--repo", repo,
		"--json", "state,isDraft,headRefOid,mergeStateStatus,title,body,files,reviews")
	if err != nil {
		return nil, err
	}
	var info PRInfo
	if err := unmarshalJSONObject(out, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (c *execGHClient) ViewPRFiles(repo string, pr int) ([]string, error) {
	out, _, _, err := c.run("pr", "view", strconv.Itoa(pr), "--repo", repo, "--json", "files")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Files []PRFile `json:"files"`
	}
	if err := unmarshalJSONObject(out, &resp); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(resp.Files))
	for _, f := range resp.Files {
		if f.Path != "" {
			paths = append(paths, f.Path)
		}
	}
	return paths, nil
}

func (c *execGHClient) MergeQueue(owner, name string) (*QueueInfo, error) {
	out, _, _, err := c.run("api", "graphql",
		"-f", "query="+queueGraphQLQuery,
		"-F", "owner="+owner,
		"-F", "name="+name)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data struct {
			Repository *struct {
				MergeQueue *struct {
					Entries struct {
						PageInfo struct {
							HasNextPage bool `json:"hasNextPage"`
						} `json:"pageInfo"`
						Nodes []*struct {
							Position   int `json:"position"`
							HeadCommit *struct {
								OID string `json:"oid"`
							} `json:"headCommit"`
							PullRequest struct {
								Number int `json:"number"`
							} `json:"pullRequest"`
						} `json:"nodes"`
					} `json:"entries"`
				} `json:"mergeQueue"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := unmarshalJSONObject(out, &resp); err != nil || resp.Data.Repository == nil {
		return nil, fmt.Errorf("merge-queue GraphQL read failed")
	}
	info := &QueueInfo{}
	if mq := resp.Data.Repository.MergeQueue; mq != nil {
		info.HasNextPage = mq.Entries.PageInfo.HasNextPage
		for _, n := range mq.Entries.Nodes {
			if n == nil {
				return nil, fmt.Errorf("merge-queue GraphQL read failed: null entry")
			}
			oid := ""
			if n.HeadCommit != nil {
				oid = n.HeadCommit.OID
			}
			info.Entries = append(info.Entries, QueueEntry{
				Position:   n.Position,
				HeadCommit: oid,
				PRNumber:   n.PullRequest.Number,
			})
		}
	}
	return info, nil
}

type ghAPIError struct {
	exitCode int
	firstErr string
	err      error
}

func (e *ghAPIError) Error() string {
	return fmt.Sprintf("(exit %d): %s", e.exitCode, e.firstErr)
}

func (e *ghAPIError) Unwrap() error {
	return e.err
}

func firstLineTruncated(b []byte, limit int) string {
	s := string(b)
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[:nl]
	}
	s = strings.TrimSuffix(s, "\r")
	if len(s) > limit {
		return s[:limit]
	}
	return s
}

func (c *execGHClient) CheckRuns(repo, sha string, filterAll bool) ([]CheckRun, error) {
	endpoint := fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=100", repo, sha)
	if filterAll {
		endpoint += "&filter=all"
	}
	out, stderr, rc, err := c.run("api", "--paginate", endpoint)
	if err != nil {
		return nil, &ghAPIError{exitCode: rc, firstErr: firstLineTruncated(stderr, 160), err: err}
	}
	return parsePaginatedCheckRuns(out)
}

func parsePaginatedCheckRuns(raw []byte) ([]CheckRun, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("unparseable check-runs JSON: empty response")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var runs []CheckRun
	pages := 0
	for {
		var pageRaw json.RawMessage
		if err := dec.Decode(&pageRaw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("unparseable check-runs JSON: %w", err)
		}
		pages++
		var page struct {
			CheckRuns *[]json.RawMessage `json:"check_runs"`
		}
		if err := unmarshalJSONObject(pageRaw, &page); err != nil {
			return nil, fmt.Errorf("unparseable check-runs JSON: %w", err)
		}
		if page.CheckRuns == nil {
			return nil, fmt.Errorf("unparseable check-runs JSON: missing check_runs array")
		}
		for _, elemRaw := range *page.CheckRuns {
			var r struct {
				ID          *int64 `json:"id"`
				Name        string `json:"name"`
				Status      string `json:"status"`
				Conclusion  string `json:"conclusion"`
				CompletedAt string `json:"completed_at"`
				CheckSuite  *struct {
					ID int64 `json:"id"`
				} `json:"check_suite"`
			}
			if err := unmarshalJSONObject(elemRaw, &r); err != nil {
				return nil, fmt.Errorf("unparseable check-runs JSON: check_runs element: %w", err)
			}
			var suite int64
			if r.CheckSuite != nil {
				suite = r.CheckSuite.ID
			}
			runs = append(runs, CheckRun{
				ID:          r.ID,
				Name:        r.Name,
				Status:      r.Status,
				Conclusion:  r.Conclusion,
				CompletedAt: r.CompletedAt,
				Suite:       suite,
			})
		}
	}
	if pages == 0 {
		return nil, fmt.Errorf("unparseable check-runs JSON: empty response")
	}
	return runs, nil
}

func (c *execGHClient) CommitStatuses(repo, sha string) ([]CommitStatus, error) {
	endpoint := fmt.Sprintf("repos/%s/commits/%s/status?per_page=100", repo, sha)
	out, stderr, rc, err := c.run("api", endpoint)
	if err != nil {
		return nil, &ghAPIError{exitCode: rc, firstErr: firstLineTruncated(stderr, 160), err: err}
	}
	var obj map[string]json.RawMessage
	if err := unmarshalJSONObject(out, &obj); err != nil {
		return nil, fmt.Errorf("unparseable JSON: %w", err)
	}
	rawStatuses, hasStatuses := obj["statuses"]
	if !hasStatuses {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(rawStatuses)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("unparseable JSON: statuses must be an array")
	}
	var rawElems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawElems); err != nil {
		return nil, fmt.Errorf("unparseable JSON: %w", err)
	}
	statuses := make([]CommitStatus, 0, len(rawElems))
	for _, elemRaw := range rawElems {
		var st CommitStatus
		if err := unmarshalJSONObject(elemRaw, &st); err != nil {
			return nil, fmt.Errorf("unparseable JSON: statuses element: %w", err)
		}
		statuses = append(statuses, st)
	}
	return statuses, nil
}

func (c *execGHClient) ReviewThreads(owner, name string, pr int) (*ReviewThreadsInfo, error) {
	out, _, _, err := c.run("api", "graphql",
		"-f", "query="+threadsGraphQLQuery,
		"-F", "owner="+owner,
		"-F", "name="+name,
		"-F", "pr="+strconv.Itoa(pr))
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads *struct {
						TotalCount int `json:"totalCount"`
						PageInfo   struct {
							HasNextPage bool `json:"hasNextPage"`
						} `json:"pageInfo"`
						Nodes []*struct {
							IsResolved bool `json:"isResolved"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := unmarshalJSONObject(out, &resp); err != nil || resp.Data.Repository.PullRequest.ReviewThreads == nil {
		return nil, fmt.Errorf("reviewThreads GraphQL read failed")
	}
	rt := resp.Data.Repository.PullRequest.ReviewThreads
	nodes := make([]bool, len(rt.Nodes))
	for i, n := range rt.Nodes {
		if n == nil {
			return nil, fmt.Errorf("reviewThreads GraphQL read failed: null thread node")
		}
		nodes[i] = n.IsResolved
	}
	return &ReviewThreadsInfo{
		TotalCount:  rt.TotalCount,
		HasNextPage: rt.PageInfo.HasNextPage,
		Nodes:       nodes,
	}, nil
}
