// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import "time"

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
  --- between 9 and 6 PST
  AND EXTRACT(HOUR FROM start_time) IN (1, 17, 18, 19, 20, 21, 22, 23, 24)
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

var botCountQuery string = `
SELECT device_type, bot_count
FROM
  (
    SELECT
      (
        SELECT
          values
        FROM
          UNNEST(bot.dimensions)
        WHERE
          key = 'device_type'
        LIMIT 1
      )[OFFSET(0)]
        AS device_type,
      COUNT(DISTINCT bot.bot_id) AS bot_count
    FROM chrome-swarming.swarming.bot_events
    WHERE
      event_time >= TIMESTAMP("%s")
      AND event_time <= TIMESTAMP("%s")
      AND ARRAY_LENGTH(bot.pools) != 0
      AND bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%%'
    GROUP BY device_type
  )
WHERE device_type IS NOT NULL

`

// Result object for botCountQuery

type DeviceCount struct {
	DeviceType string `json:"device_type"`
	BotCount   int    `json:"bot_count"`
}

// Fetches builder runs that ran on physical devices.

var testingTasksQuery string = `
CREATE TEMP FUNCTION array_fetch(
  bucket ANY TYPE, lookup_key STRING)
RETURNS STRING
AS (
  (SELECT values FROM UNNEST(bucket) WHERE key = lookup_key LIMIT 1)[OFFSET(0)]
);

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
      AND EXTRACT(HOUR FROM b.create_time)
        IN (1, 17, 18, 19, 20, 21, 22, 23, 24)
      AND EXTRACT(DAYOFWEEK FROM b.create_time) IN (2, 3, 4, 5, 6)
  ),
  task_info_internal AS (
    SELECT
      TIMESTAMP_DIFF(c.end_time, c.start_time, MICROSECOND) * 1000
        AS duration_nanos,
      request.root_task_id,
      CASE
        WHEN
          array_fetch(
            c.request.task_slices[OFFSET(0)].properties.dimensions,
            'device_type')
          IS NULL
          THEN 'gce'
        ELSE
          array_fetch(
            c.request.task_slices[OFFSET(0)].properties.dimensions,
            'device_type')
        END
        AS device_type
    FROM chrome-swarming.swarming.task_results_summary AS c
    WHERE
      c.create_time >= TIMESTAMP('%s')
      AND c.create_time <= TIMESTAMP('%s')
      AND EXTRACT(HOUR FROM c.create_time)
        IN (1, 17, 18, 19, 20, 21, 22, 23, 24)
      AND EXTRACT(DAYOFWEEK FROM c.create_time) IN (2, 3, 4, 5, 6)
      AND c.bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%%'
  ),
  device_testing_tasks AS (
    SELECT
      b.builder,
      b.create_time_nanos,
      b.is_try,
      b.duration_nanos AS build_duration_nanos,
      t.duration_nanos AS task_duration_nanos,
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
	Builder    string        `json:"builder"`
	CreateTime time.Time     `json:"create_time_nanos"`
	Duration   time.Duration `json:"task_duration_nanos"`
	DeviceType string        `json:"device_type"`
	IsTry      bool          `json:"is_try"`
}
