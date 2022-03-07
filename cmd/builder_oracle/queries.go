// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import "time"

// Helper functions that can be prepended to queries to reduce duplicated code
var helperFunctions string = `
CREATE TEMP FUNCTION KEY_EXISTS(t ANY TYPE, k STRING)
RETURNS BOOL
AS (
  EXISTS(SELECT 1 from UNNEST(t) WHERE key = k)
);

CREATE TEMP FUNCTION GET_VALUE(t ANY TYPE, k STRING)
AS (
  (SELECT values FROM UNNEST(t) WHERE key = k LIMIT 1)[OFFSET(0)]
);


CREATE TEMP FUNCTION TO_MACHINE(t ANY TYPE)
RETURNS STRING
AS (
  (
    SELECT
      CASE
        WHEN
          KEY_EXISTS(t.bot.dimensions, 'device_type')
          THEN
            GET_VALUE(t.bot.dimensions, 'device_type')
        WHEN
          GET_VALUE(t.bot.dimensions, 'machine_type')
          = 'n1-highmem-8'
          THEN 'Cavium'
        WHEN
          KEY_EXISTS(t.bot.dimensions, 'gce') AND GET_VALUE(t.bot.dimensions, 'gce')='1'
          THEN 'gce'
        WHEN
          KEY_EXISTS(t.bot.dimensions, 'os')
          THEN
            GET_VALUE(t.bot.dimensions, 'os')
        ELSE 'Misc'
        END
    FROM (SELECT 1 AS foo)
  )
);
`

// Fetches an hour with the highest count of builds to approximate a point in time where
// we have the most demand on physical devices

var periodOfInterestQuery string = `
SELECT
  COUNT(*) AS builds,
  TIMESTAMP_TRUNC(start_time, HOUR, 'America/Los_Angeles') AS hour,
FROM cr-buildbucket.fuchsia.builds
WHERE
  create_time < TIMESTAMP_SUB(
    TIMESTAMP_TRUNC(CURRENT_TIMESTAMP(), DAY, 'America/Los_Angeles'),
    INTERVAL 2 DAY)
  AND create_time > TIMESTAMP_SUB(
    TIMESTAMP_TRUNC(CURRENT_TIMESTAMP(), DAY, 'America/Los_Angeles'),
    INTERVAL 30 DAY)
  AND EXTRACT(HOUR FROM start_time AT TIME ZONE 'America/Los_Angeles') IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
GROUP BY hour
ORDER BY builds DESC
LIMIT 1
`

// Result object for periodOfInterestQuery
type PeriodOfInterest struct {
	Builds int64     `json:"builds"`
	Hour   time.Time `json:"hour"`
}

// Fetches the average build time for tasks to use in simulation if a recorded build didn't have an
// actual runtime (in the case of aborted builds)

var avgTaskRuntimeQuery string = `
SELECT
  CAST(avg(TIMESTAMP_DIFF(end_time, start_time, MICROSECOND)) AS Integer)
  * 1000 AS runtime_nanos
FROM chrome-swarming.swarming.task_results_summary
WHERE
  create_time >= TIMESTAMP("%s")
  AND create_time <= TIMESTAMP("%s")
  AND create_time IS NOT NULL
  AND bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%%'

`

// Result object for avgTaskRuntimeQuery
type AvgTaskDuration struct {
	AvgDuration time.Duration `json:"runtime_nanos"`
}

// Fetches counts of distinct machine ids during specified timeframe to approximate available capacity

var botCountQuery string = helperFunctions + `
SELECT
  TO_MACHINE(r) AS device_type,
  COUNT(DISTINCT r.bot.bot_id) AS bot_count
FROM chrome-swarming.swarming.bot_events AS r
WHERE
  r.event_time >= TIMESTAMP('%s')
  AND r.event_time <= TIMESTAMP('%s')
  AND ARRAY_LENGTH(r.bot.pools) != 0
  AND r.bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%%'
GROUP BY device_type
`

// Result object for botCountQuery

type DeviceCount struct {
	DeviceType string `json:"device_type"`
	BotCount   int    `json:"bot_count"`
}

// Fetches builder runs that ran on physical devices.

var testingTasksQuery string = helperFunctions + `
WITH
  build_info AS (
    SELECT
      b.builder.project || '/' || b.builder.bucket || '/' || b.builder.builder
        AS builder,
      b.builder.bucket AS bucket,
      b.id,
      b.create_time AS create_time_nanos,
      b.infra.swarming.task_id,
      TIMESTAMP_DIFF(b.end_time, b.start_time, MICROSECOND) * 1000
        AS duration_nanos,
      EXISTS(SELECT 1 FROM UNNEST(tags) WHERE value = 'cq') AS is_try
    FROM
      cr-buildbucket.fuchsia.builds AS b
    WHERE
      b.create_time >= TIMESTAMP('%s')
      AND b.create_time <= TIMESTAMP('%s')
      AND EXTRACT(HOUR FROM b.create_time AT TIME ZONE 'America/Los_Angeles') IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(DAYOFWEEK FROM b.create_time AT TIME ZONE 'America/Los_Angeles') IN (2, 3, 4, 5, 6)
  ),
  task_info_internal AS (
    SELECT
      TIMESTAMP_DIFF(c.end_time, c.start_time, MICROSECOND) * 1000
        AS duration_nanos,
      TIMESTAMP_DIFF(c.start_time, c.create_time, MICROSECOND) * 1000
        AS pending_duration_nanos,
      request.root_task_id,
      TO_MACHINE(c) AS device_type
    FROM chrome-swarming.swarming.task_results_summary AS c
    WHERE
      c.create_time >= TIMESTAMP('%s')
      AND c.create_time <= TIMESTAMP('%s')
      AND EXTRACT(HOUR FROM c.create_time AT TIME ZONE 'America/Los_Angeles') IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(DAYOFWEEK FROM c.create_time AT TIME ZONE 'America/Los_Angeles') IN (2, 3, 4, 5, 6)
      AND c.bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%%'
  ),
  device_testing_tasks AS (
    SELECT
      b.builder,
      b.create_time_nanos,
      b.is_try,
      b.duration_nanos AS build_duration_nanos,
      t.duration_nanos AS task_duration_nanos,
      t.pending_duration_nanos,
      t.device_type,
    FROM build_info AS b
    INNER JOIN task_info_internal AS t
      ON t.root_task_id = b.task_id
    ORDER BY b.create_time_nanos, t.duration_nanos ASC
  )
SELECT * FROM device_testing_tasks
`

// Result object for testingTasksQuery

type TestingTask struct {
	Builder         string        `json:"builder"`
	CreateTime      time.Time     `json:"create_time_nanos"`
	Duration        time.Duration `json:"task_duration_nanos"`
	PendingDuration time.Duration `json:"pending_duration_nanos"`
	DeviceType      string        `json:"device_type"`
	IsTry           bool          `json:"is_try"`
}
