// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
}

func (c *execGHClient) run(args ...string) ([]byte, []byte, int, error) {
	// #nosec G204 -- c.bin is "gh" or test override GH; args are read-only subcommands.
	cmd := exec.Command(c.bin, args...)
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
	return stdout.Bytes(), stderr.Bytes(), 1, err
}

func (c *execGHClient) RepoSlug() (string, error) {
	out, _, _, err := c.run("repo", "view", "--json", "nameWithOwner")
	if err != nil {
		return "", err
	}
	var resp struct {
		NameWithOwner string `json:"nameWithOwner"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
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
	if err := json.Unmarshal(out, &info); err != nil {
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
	if err := json.Unmarshal(out, &resp); err != nil {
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
						Nodes []struct {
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
	if err := json.Unmarshal(out, &resp); err != nil || resp.Data.Repository == nil {
		return nil, fmt.Errorf("merge-queue GraphQL read failed")
	}
	info := &QueueInfo{}
	if mq := resp.Data.Repository.MergeQueue; mq != nil {
		info.HasNextPage = mq.Entries.PageInfo.HasNextPage
		for _, n := range mq.Entries.Nodes {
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
}

func (e *ghAPIError) Error() string {
	return fmt.Sprintf("(exit %d): %s", e.exitCode, e.firstErr)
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
		return nil, &ghAPIError{exitCode: rc, firstErr: firstLineTruncated(stderr, 160)}
	}
	return parsePaginatedCheckRuns(out)
}

func parsePaginatedCheckRuns(raw []byte) ([]CheckRun, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var runs []CheckRun
	for {
		var page struct {
			CheckRuns []struct {
				ID          *int64 `json:"id"`
				Name        string `json:"name"`
				Status      string `json:"status"`
				Conclusion  string `json:"conclusion"`
				CompletedAt string `json:"completed_at"`
				CheckSuite  *struct {
					ID int64 `json:"id"`
				} `json:"check_suite"`
			} `json:"check_runs"`
		}
		if err := dec.Decode(&page); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("unparseable check-runs JSON: %w", err)
		}
		for _, r := range page.CheckRuns {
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
	return runs, nil
}

func (c *execGHClient) CommitStatuses(repo, sha string) ([]CommitStatus, error) {
	endpoint := fmt.Sprintf("repos/%s/commits/%s/status?per_page=100", repo, sha)
	out, stderr, rc, err := c.run("api", endpoint)
	if err != nil {
		return nil, &ghAPIError{exitCode: rc, firstErr: firstLineTruncated(stderr, 160)}
	}
	var resp struct {
		Statuses []CommitStatus `json:"statuses"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("unparseable JSON: %w", err)
	}
	return resp.Statuses, nil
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
						Nodes []struct {
							IsResolved bool `json:"isResolved"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil || resp.Data.Repository.PullRequest.ReviewThreads == nil {
		return nil, fmt.Errorf("reviewThreads GraphQL read failed")
	}
	rt := resp.Data.Repository.PullRequest.ReviewThreads
	nodes := make([]bool, len(rt.Nodes))
	for i, n := range rt.Nodes {
		nodes[i] = n.IsResolved
	}
	return &ReviewThreadsInfo{
		TotalCount:  rt.TotalCount,
		HasNextPage: rt.PageInfo.HasNextPage,
		Nodes:       nodes,
	}, nil
}
