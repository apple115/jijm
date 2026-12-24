package model

import "time"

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
