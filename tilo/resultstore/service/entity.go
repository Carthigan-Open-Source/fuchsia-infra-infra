// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package service

// This file contains versions of ResultStore Upload API proto messages which can be
// easily filled from user input.  Each entity may be converted to its ResulStore Upload
// API counterpart and passed to the Result Store Service.
import (
	"log"
	"time"

	"github.com/golang/protobuf/ptypes/duration"
	"github.com/golang/protobuf/ptypes/timestamp"
	api "google.golang.org/genproto/googleapis/devtools/resultstore/v2"
)

func timeToProtoTimestamp(t time.Time) *timestamp.Timestamp {
	return &timestamp.Timestamp{
		Seconds: t.Unix(),
		Nanos:   int32(t.Nanosecond()),
	}
}

func durationToProtoDuration(d time.Duration) *duration.Duration {
	return &duration.Duration{
		Seconds: int64(d.Seconds()),
		Nanos:   int32(d.Nanoseconds() % int64(time.Second)),
	}
}

// Invocation maps to a ResultStore Invocation. See full docs at:
// https://github.com/googleapis/googleapis/blob/master/google/devtools/resultstore/v2/invocation.proto
type Invocation struct {
	ID         string
	ProjectID  string
	Users      []string
	Labels     []string
	Properties map[string]string
	LogURL     string
	Status     InvocationStatus
	StartTime  time.Time
	Duration   time.Duration
}

func (i *Invocation) ToResultStoreInvocation() *api.Invocation {
	return &api.Invocation{
		StatusAttributes: &api.StatusAttributes{
			Status: i.Status.ToResultStoreStatus(),
		},
		Timing: &api.Timing{
			StartTime: timeToProtoTimestamp(i.StartTime),
			Duration:  durationToProtoDuration(i.Duration),
		},
		InvocationAttributes: &api.InvocationAttributes{
			ProjectId: i.ProjectID,
			Users:     i.Users,
			Labels:    i.Labels,
		},
		Files: []*api.File{
			&api.File{Uid: "invocation.log", Uri: i.LogURL},
		},
		Properties: propertiesFromMap(i.Properties),
	}
}

// Configuration maps to a ResultStore Configuration.  See full docs at:
// https://github.com/googleapis/googleapis/blob/master/google/devtools/resultstore/v2/configuration.proto
type Configuration struct {
	ID           string
	InvocationID string
	Properties   map[string]string
}

func (c *Configuration) ToResultStoreConfiguration() *api.Configuration {
	return &api.Configuration{
		Id: &api.Configuration_Id{
			InvocationId:    c.InvocationID,
			ConfigurationId: c.ID,
		},
		Properties: propertiesFromMap(c.Properties),
	}
}

// Target maps to a ResultStore Target.  See full docs at:
// https://github.com/googleapis/googleapis/blob/master/google/devtools/resultstore/v2/target.proto
type Target struct {
	ID           string
	InvocationID string
	Properties   map[string]string
	Status       TargetStatus
	StartTime    time.Time
	Duration     time.Duration
}

func (t *Target) ToResultStoreTarget() *api.Target {
	return &api.Target{
		Id: &api.Target_Id{
			InvocationId: t.InvocationID,
			TargetId:     t.ID,
		},
		Timing: &api.Timing{
			StartTime: timeToProtoTimestamp(t.StartTime),
			Duration:  durationToProtoDuration(t.Duration),
		},
		StatusAttributes: &api.StatusAttributes{
			Status: t.Status.ToResultStoreStatus(),
		},
		Properties: propertiesFromMap(t.Properties),
		Visible:    true,
	}
}

// ConfiguredTarget maps to a ResultStore ConfiguredTarget.  See full docs at:
// https://github.com/googleapis/googleapis/blob/master/google/devtools/resultstore/v2/configured_target.proto
type ConfiguredTarget struct {
	ConfigID   string
	Properties map[string]string
	Status     TargetStatus
	StartTime  time.Time
	Duration   time.Duration
}

func (t *ConfiguredTarget) ToResultStoreConfiguredTarget() *api.ConfiguredTarget {
	return &api.ConfiguredTarget{
		StatusAttributes: &api.StatusAttributes{
			Status: t.Status.ToResultStoreStatus(),
		},
		Timing: &api.Timing{
			StartTime: timeToProtoTimestamp(t.StartTime),
			Duration:  durationToProtoDuration(t.Duration),
		},
		Properties: propertiesFromMap(t.Properties),
	}
}

// TestAction maps to a ResultStore Action with a child TestAction.  See full docs at:
// https://github.com/googleapis/googleapis/blob/master/google/devtools/resultstore/v2/action.proto
type TestAction struct {
	ID           string
	InvocationID string
	TargetID     string
	ConfigID     string
	TestSuite    string
	TestLogURI   string
	StartTime    time.Time
	Duration     time.Duration
	Status       TestStatus
}

func (a *TestAction) ToResultStoreAction() *api.Action {
	return &api.Action{
		Id: &api.Action_Id{
			InvocationId:    a.InvocationID,
			TargetId:        a.TargetID,
			ConfigurationId: a.ConfigID,
			ActionId:        "test",
		},
		StatusAttributes: &api.StatusAttributes{
			Status: a.Status.ToResultStoreStatus(),
		},
		ActionType: &api.Action_TestAction{
			TestAction: &api.TestAction{
				TestSuite: &api.TestSuite{
					SuiteName: a.TestSuite,
				},
			},
		},
		Files: []*api.File{
			&api.File{
				Uid: "test.log",
				Uri: a.TestLogURI,
			},
		},
		Timing: &api.Timing{
			StartTime: timeToProtoTimestamp(a.StartTime),
			Duration:  durationToProtoDuration(a.Duration),
		},
	}
}

// TestStatus describes the result of running a test.
type TestStatus string

// TestStatus constants
const (
	TestPassed  = TestStatus("PASS")
	TestFailed  = TestStatus("FAIL")
	TestTimeout = TestStatus("TIMEOUT")
)

func (r *TestStatus) ToResultStoreStatus() api.Status {
	switch *r {
	case TestPassed:
		return api.Status_PASSED
	case TestFailed:
		return api.Status_FAILED
	case TestTimeout:
		return api.Status_TIMED_OUT
	default:
		log.Printf("unknown test status: %v", *r)
		return api.Status_UNKNOWN
	}
}

// InvocationStatus describes the result of an Invocation.
type InvocationStatus string

// InvocationStatus constants.
const (
	InvocationSucceeded = InvocationStatus("SUCCEEDED")
	InvocationFailed    = InvocationStatus("FAILED")
)

func (r *InvocationStatus) ToResultStoreStatus() api.Status {
	switch *r {
	case InvocationSucceeded:
		return api.Status_PASSED
	case InvocationFailed:
		return api.Status_FAILED
	default:
		log.Printf("unknown invocation status: %v", *r)
		return api.Status_UNKNOWN
	}
}

// TargetStatus describes the result of running a test.
type TargetStatus string

// TestStatus constants
const (
	TargetBuilding  = TargetStatus("BUILDING")
	TargetTesting   = TargetStatus("TESTING")
	TargetSucceeded = TargetStatus("SUCCEEDED")
	TargetFailed    = TargetStatus("FAILED")
)

func (r *TargetStatus) ToResultStoreStatus() api.Status {
	switch *r {
	case TargetBuilding:
		return api.Status_BUILDING
	case TargetTesting:
		return api.Status_TESTING
	case TargetSucceeded:
		return api.Status_PASSED
	case TargetFailed:
		return api.Status_FAILED
	default:
		log.Printf("unknown target status: %v", *r)
		return api.Status_UNKNOWN
	}
}
func propertiesFromMap(input map[string]string) []*api.Property {
	var props []*api.Property
	for k, v := range input {
		props = append(props, &api.Property{Key: k, Value: v})
	}
	return props
}
