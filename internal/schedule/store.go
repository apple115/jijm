package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/fileutil"
)

type Task struct {
	ID         string    `json:"id"`
	ProjectID  string    `json:"project_id"`
	Title      string    `json:"title"`
	Message    string    `json:"message"`
	Expression string    `json:"expression"`
	Zone       string    `json:"zone"`
	Enabled    bool      `json:"enabled"`
	Bypass     bool      `json:"bypass_permissions"`
	Next       time.Time `json:"next"`
}

type Draft struct {
	Title      string `json:"title"`
	Expression string `json:"expression"`
	Message    string `json:"message"`
}

// Store is owned by the host event loop, alongside its chat runtime.
type Store struct {
	path  string
	tasks []Task
}

func Open(path string) (*Store, error) {
	store := &Store{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &store.tasks); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) List(projectID string) []Task {
	var tasks []Task
	for _, task := range s.tasks {
		if task.ProjectID == projectID {
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func (s *Store) Get(projectID, id string) (Task, error) {
	if index := s.index(projectID, id); index >= 0 {
		return s.tasks[index], nil
	}
	return Task{}, fmt.Errorf("定时任务不存在")
}

func (s *Store) Save(projectID string, task Task, now time.Time) (Task, error) {
	task.ProjectID = projectID
	task.Title = strings.TrimSpace(task.Title)
	task.Expression = strings.Join(strings.Fields(task.Expression), " ")
	task.Zone = strings.TrimSpace(task.Zone)
	if task.Title == "" || strings.TrimSpace(task.Message) == "" {
		return Task{}, fmt.Errorf("请填写标题和首条消息")
	}
	cron, err := Parse(task.Expression, task.Zone)
	if err != nil {
		return Task{}, err
	}
	next := cron.Next(now)
	if next.IsZero() {
		return Task{}, fmt.Errorf("此周期没有可用的发起时间")
	}
	tasks := slices.Clone(s.tasks)
	task.Next = time.Time{}
	if task.Enabled {
		task.Next = next
	}
	if task.ID == "" {
		task.ID = core.NewChatID()
		for slices.ContainsFunc(tasks, func(other Task) bool { return other.ID == task.ID }) {
			task.ID = core.NewChatID()
		}
		tasks = append(tasks, task)
	} else {
		i := s.index(projectID, task.ID)
		if i < 0 {
			return Task{}, fmt.Errorf("定时任务不存在")
		}
		old := tasks[i]
		if old.Enabled && task.Enabled && old.Expression == task.Expression && old.Zone == task.Zone {
			task.Next = old.Next
		}
		tasks[i] = task
	}
	return task, s.write(tasks)
}

func (s *Store) Delete(projectID, id string) error {
	i := s.index(projectID, id)
	if i < 0 {
		return fmt.Errorf("定时任务不存在")
	}
	return s.write(slices.Delete(slices.Clone(s.tasks), i, i+1))
}

// Due consumes each due time once, advancing stale cursors without dispatch.
func (s *Store) Due(now time.Time, ownsProject func(string) bool) ([]Task, error) {
	var tasks []Task
	var due []Task
	for i, task := range s.tasks {
		if !task.Enabled || task.Next.After(now) || !ownsProject(task.ProjectID) {
			continue
		}
		cron, err := Parse(task.Expression, task.Zone)
		if err != nil {
			return nil, err
		}
		if tasks == nil {
			tasks = slices.Clone(s.tasks)
		}
		tasks[i].Next = cron.Next(now)
		if tasks[i].Next.IsZero() {
			tasks[i].Enabled = false
		}
		if task.Next.After(now.Add(-time.Minute)) {
			due = append(due, task)
		}
	}
	if tasks == nil {
		return nil, nil
	}
	if err := s.write(tasks); err != nil {
		return nil, err
	}
	return due, nil
}

func (s *Store) index(projectID, id string) int {
	return slices.IndexFunc(s.tasks, func(task Task) bool { return task.ProjectID == projectID && task.ID == id })
}

func (s *Store) write(tasks []Task) error {
	if err := fileutil.WriteJSONAtomic(s.path, 0600, tasks); err != nil {
		return err
	}
	s.tasks = tasks
	return nil
}
