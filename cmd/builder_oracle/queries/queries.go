// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package queries

// HelperFunctions is a series of UDFs that can be prepended to queries to reduce duplicated code.
var HelperFunctions string = `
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

// AvgTaskRuntime is a query that fetches the average runtime for builder subtasks.
// To run an example of this query: go/bo-avg-task-runtime
var AvgTaskRuntime string = `
SELECT
  CAST(avg(TIMESTAMP_DIFF(end_time, start_time, MICROSECOND)) AS Integer)
  * 1000 AS runtime_nanos
FROM chrome-swarming.swarming.task_results_summary
WHERE
  create_time >= @StartTime
  AND create_time <= @EndTime
  AND create_time IS NOT NULL
  AND bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%'
`

// BotCounts is a query that fetches counts of distinct machine ids during specified timeframe.
// To run an example of this query: go/bo-bot-counts
var BotCounts string = HelperFunctions + `
WITH
  bot_events_all AS (
    SELECT *, "internal" as externality FROM chrome-swarming.swarming.bot_events
    UNION ALL
    (SELECT *, "external" as externality FROM chromium-swarm.swarming.bot_events)
  )
SELECT
  CONCAT(externality, '_', TO_MACHINE(r)) AS device_type,
  COUNT(DISTINCT r.bot.bot_id) AS bot_count,
FROM bot_events_all AS r
WHERE
  r.event_time >= @StartTime
  AND r.event_time <= @EndTime
  AND ARRAY_LENGTH(r.bot.pools)
    != 0
  AND r.bot.pools[OFFSET(0)]
    LIKE 'fuchsia.tests%'
GROUP BY device_type
`

// TestingTasks is a query that fetches builder subtasks over the specified timeframe.
// To run an example of this query: go/bo-testing-tasks
var TestingTasks string = HelperFunctions + `
WITH
  build_info AS (
    SELECT
      b.builder.builder
        AS builder,
      b.input.gitiles_commit.project AS project,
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
      b.create_time >= @StartTime
      AND b.create_time <= @EndTime
      AND EXTRACT(HOUR FROM b.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(
        DAYOFWEEK FROM b.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (2, 3, 4, 5, 6)
  ),
  swarming_all AS (
    SELECT *, "internal" as externality FROM chrome-swarming.swarming.task_results_summary
    UNION ALL
    (SELECT *, "external" as externality FROM chromium-swarm.swarming.task_results_summary)
  ),
  task_info_all AS (
    SELECT
      TIMESTAMP_DIFF(c.end_time, c.start_time, MICROSECOND) * 1000
        AS duration_nanos,
      TIMESTAMP_DIFF(c.start_time, c.create_time, MICROSECOND) * 1000
        AS pending_duration_nanos,
      request.root_task_id,
      CONCAT(c.externality, '_', TO_MACHINE(c)) AS device_type,
      CAST(
        (SELECT SUM(expiration) FROM c.request.task_slices) * 1000 * 1000 * 1000
        AS BIGINT) AS expiration_nanos,
    FROM swarming_all AS c
    WHERE
      c.create_time >= @StartTime
      AND c.create_time <= @EndTime
      AND EXTRACT(HOUR FROM c.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(
        DAYOFWEEK FROM c.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (2, 3, 4, 5, 6)
        AND c.bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%'
  ),
  device_testing_tasks AS (
    SELECT
      b.bucket,
      b.builder,
      b.project,
      b.create_time_nanos,
      b.is_try,
      b.duration_nanos AS build_duration_nanos,
      t.duration_nanos AS task_duration_nanos,
      t.pending_duration_nanos,
      t.device_type,
      t.expiration_nanos,
      FROM build_info AS b
    LEFT JOIN task_info_all AS t
      ON t.root_task_id = b.task_id
    ORDER BY b.create_time_nanos, t.duration_nanos ASC
  )
SELECT * FROM device_testing_tasks
`

// BuilderTestingTaskProfiles is a query that fetches the average machine footprint of a builder.
// To run an example of this query: go/bo-builder-testing-task-profiles
var BuilderTestingTaskProfiles = HelperFunctions + `
WITH
  build_info AS (
    SELECT
      b.builder.builder AS builder,
      b.infra.swarming.task_id,
      TIMESTAMP_DIFF(b.end_time, b.start_time, MICROSECOND) * 1000
        AS duration_nanos,
    FROM
      cr-buildbucket.fuchsia.builds AS b
    WHERE
      b.create_time > @StartTime
      AND b.create_time < @EndTime
      AND EXTRACT(HOUR FROM b.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(
        DAYOFWEEK FROM b.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (2, 3, 4, 5, 6)
  ),
  swarming_all AS (
    SELECT * FROM chrome-swarming.swarming.task_results_summary
    UNION ALL
    (SELECT * FROM chromium-swarm.swarming.task_results_summary)
  ),
  task_info_all AS (
    SELECT
      TIMESTAMP_DIFF(c.end_time, c.start_time, MICROSECOND) * 1000
        AS duration_nanos,
      TIMESTAMP_DIFF(c.start_time, c.create_time, MICROSECOND) * 1000
        AS pending_duration_nanos,
      request.root_task_id,
      TO_MACHINE(c) AS device_type,
      CAST(
        (SELECT SUM(expiration) FROM c.request.task_slices) * 1000 * 1000 * 1000
        AS BIGINT) AS expiration_nanos,
    FROM swarming_all AS c
    WHERE
      c.create_time > @StartTime
      AND c.create_time < @EndTime
      AND EXTRACT(HOUR FROM c.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(
        DAYOFWEEK FROM c.create_time AT TIME ZONE 'America/Los_Angeles')
        IN (2, 3, 4, 5, 6)
      AND c.bot.pools[OFFSET(0)] LIKE 'fuchsia.tests%'
  ),
  device_testing_tasks AS (
    SELECT
      b.builder,
      b.duration_nanos AS build_duration_nanos,
      t.duration_nanos AS task_duration_nanos,
      t.device_type,
      t.root_task_id,
      t.expiration_nanos,
    FROM build_info AS b
    JOIN task_info_all AS t
      ON t.root_task_id = b.task_id
  ),
  device_footprints AS (
    SELECT
      builder,
      ARRAY_AGG(
        STRUCT(
          avg_tasks AS avg_tasks,
          avg_task_duration AS avg_task_duration,
          device_type AS device_type,
          expiration_nanos AS expiration_nanos)) AS device_footprints
    FROM
      (
        SELECT
          ROUND(avg(num_tasks)) AS avg_tasks,
          ROUND(avg(avg_task_duration)) AS avg_task_duration,
          builder,
          device_type,
          ROUND(avg(expiration_nanos)) AS expiration_nanos,
        FROM
          (
            SELECT
              builder,
              root_task_id,
              device_type,
              AVG(build_duration_nanos) AS build_duration,
              COUNT(*) AS num_tasks,
              AVG(task_duration_nanos) AS avg_task_duration,
              ROUND(AVG(expiration_nanos)) AS expiration_nanos,
            FROM device_testing_tasks
            GROUP BY builder, root_task_id, device_type
          )
        GROUP BY builder, device_type
      )
    GROUP BY builder
  ),
  builder_stats AS (
    SELECT
      builder.builder AS builder,
      COUNT(*) AS total_runs,
      ROUND(AVG(TIMESTAMP_DIFF(end_time, start_time, MICROSECOND) * 1000))
        AS runtime_nanos,
      IF(
        ARRAY_LENGTH(input.gerrit_changes) > 0,
        input.gerrit_changes[OFFSET(0)].project,
        input.gitiles_commit.project
        ) AS project,
    FROM cr-buildbucket.fuchsia.builds
    WHERE
      builder.builder NOT LIKE '%-subbuild'
      AND create_time > @StartTime
      AND create_time < @EndTime
      AND EXTRACT(HOUR FROM create_time AT TIME ZONE 'America/Los_Angeles')
        IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(
        DAYOFWEEK FROM create_time AT TIME ZONE 'America/Los_Angeles')
        IN (2, 3, 4, 5, 6)
    GROUP BY builder, project
  ),
  commit_stats AS (
    SELECT
      builder.builder AS builder,
      builder.bucket AS bucket,
      IF(
        ARRAY_LENGTH(input.gerrit_changes) > 0,
        input.gerrit_changes[OFFSET(0)].project,
        input.gitiles_commit.project
      ) AS project,
      IF(
        ARRAY_LENGTH(input.gerrit_changes) > 0,
        CONCAT(CAST(input.gerrit_changes[OFFSET(0)].change AS string), ':', CAST(input.gerrit_changes[OFFSET(0)].patchset AS string)),
        input.gitiles_commit.id
      ) AS id,
      COUNTIF(status = 'FAILURE') AS failures,
      COUNTIF(status = 'SUCCESS') AS passes
    FROM cr-buildbucket.fuchsia.builds
    WHERE
      create_time > @StartTime
      AND create_time < @EndTime
      AND EXTRACT(HOUR FROM create_time AT TIME ZONE 'America/Los_Angeles')
        IN (9, 10, 11, 12, 13, 14, 15, 16, 17)
      AND EXTRACT(
        DAYOFWEEK FROM create_time AT TIME ZONE 'America/Los_Angeles')
        IN (2, 3, 4, 5, 6)
    GROUP BY builder, id, project, bucket
    ORDER BY failures DESC
  ),
  flake_stats AS (
    SELECT
      builder,
      project,
      bucket,
      SUM(CASE WHEN failures != 0 AND passes != 0 THEN failures END) AS flakes
    FROM commit_stats
    GROUP BY builder, project, bucket
    ORDER BY flakes DESC
  ),
  builder_stats_all AS (
    SELECT
      builder_stats.builder,
      builder_stats.project,
      IFNULL(flakes, 0) as flakes,
      total_runs,
      runtime_nanos,
    FROM builder_stats
    INNER JOIN flake_stats
      ON
        builder_stats.builder = flake_stats.builder
        AND builder_stats.project = flake_stats.project
  )
SELECT
  builder_stats_all.builder,
  SUM(total_runs) AS num_builds,
  SUM(flakes) as num_flakes,
  ROUND(AVG(runtime_nanos)) AS avg_build_duration,
  ANY_VALUE(device_footprints.device_footprints) as device_footprints
FROM builder_stats_all
LEFT JOIN device_footprints
  ON builder_stats_all.builder = device_footprints.builder
GROUP BY builder
`

// CommitQueueAttempts is a query that fetches all CQ attempts during the period of interest
// The results will be used to trigger builders that have been added to CQ
// To run an example of this query: go/bo-commit-queue-attempts
var CommitQueueAttempts = `
SELECT
  start_time,
  config_group
FROM commit-queue.fuchsia.attempts
WHERE
  start_time >= @StartTime
  AND start_time < @EndTime
ORDER BY start_time ASC
`
