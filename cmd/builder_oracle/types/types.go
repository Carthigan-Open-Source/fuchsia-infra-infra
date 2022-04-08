package types

import "time"

// AvgTaskDuration is the average duration of a builder subtask.
type AvgTaskDuration struct {
	AvgDuration time.Duration `json:"runtime_nanos"`
}

// DeviceCount represents the number of available devices of a specific type.
type DeviceCount struct {
	DeviceType string `json:"device_type"`
	BotCount   int    `json:"bot_count"`
}

// TestingTask is a builder testing subtask.
type TestingTask struct {
	Builder         string        `json:"builder"`
	CreateTime      time.Time     `json:"create_time_nanos"`
	Duration        time.Duration `json:"task_duration_nanos"`
	PendingDuration time.Duration `json:"pending_duration_nanos"`
	DeviceType      string        `json:"device_type"`
	IsTry           bool          `json:"is_try"`
}

// BuilderProfile is a collection of statistics about a builder.
type BuilderProfile struct {
	Builder              string                   `json:"builder"`
	NumBuilds            int                      `json:"num_builds"`
	FlakeRate            float32                  `json:"flake_rate"`
	AverageBuildDuration time.Duration            `json:"avg_build_duration"`
	DeviceFootprints     []BuilderDeviceFootprint `json:"device_footprints"`
}

// BuilderDeviceFootprint is the average device usage of a builder.
type BuilderDeviceFootprint struct {
	DeviceType          string        `json:"device_type"`
	AverageTasks        int           `json:"avg_tasks"`
	AverageTaskDuration time.Duration `json:"avg_task_duration"`
}

// CommitQueueAttempt is a record of an attempt to verify a change for a particular project.
type CommitQueueAttempt struct {
	StartTime   time.Time `json:"start_time"`
	ConfigGroup string    `json:"config_group"`
}

// StepStatus is a snapshot of the internal state of the simulation at a given step.
type StepStatus struct {
	CurrentTime  time.Time
	RunningTasks []TestingTask
	WaitingTasks []TestingTask
	IdleBots     map[string]int
	TaskRuns     []TestingTask
	WaitingTimes map[string]time.Duration
}
