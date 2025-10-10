-- Copyright 2022 The Fuchsia Authors. All rights reserved.
-- Use of this source code is governed by a BSD-style license that can be
-- found in the LICENSE file.

-- Computes the median duration of each Fuchsia test, scoped per-builder.
--
-- Input parameters:
--   project (string): Name of the LUCI project to query data from.
--   data_window_days (int): Number of days' worth of data to query.
--
-- Output columns:
--   Name (string): Name of the test.
--   Runs (int): Number of runs of this test found in the window.
--   MedianDurationMS (int): Median duration of the test.
--   Builder (string): Name of the builder from which the data comes.

WITH
  resultdb AS (
    SELECT
      IF(
        invocation.id LIKE 'build-%', CAST(SUBSTR(invocation.id, 7) AS INT64), NULL)
        AS buildid,
      *
    FROM
      (
        SELECT * FROM `luci-analysis.fuchsia.test_results`
        WHERE (
          (STRING(JSON_QUERY(variant, '$.bucket')) LIKE '%ci'
          OR STRING(JSON_QUERY(variant, '$.bucket')) LIKE '%try')
          AND STRING(JSON_QUERY(variant, '$.bucket')) NOT LIKE '%release%'
        )
      )
    WHERE partition_time > TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL @data_window_days DAY)
    -- Including only tests with `gn_label` set ensures that we ignore
    -- tefmocheck tests as well as test cases, whose durations we don't care
    -- about because they can't be scheduled independently.
    AND EXISTS(SELECT * FROM UNNEST(tags) WHERE key = "gn_label")
  ),
  buildbucket AS (
    SELECT *
    FROM `cr-buildbucket.fuchsia.builds`
    WHERE builder.project = @project
  ),
  test_durations AS (
    (
      SELECT
        r.test_id AS name,
        CAST(duration_secs * 1000 AS INT64) AS duration_ms,
        b.builder.builder AS builder,
      FROM resultdb AS r
      JOIN buildbucket AS b ON r.buildid = b.id
      WHERE
        r.status = 'PASS'
        AND r.duration_secs > 0
    )
  )
SELECT
  name AS Name,
  COUNT(*) AS Runs,
  APPROX_QUANTILES(duration_ms, 100)[OFFSET(50)] AS MedianDurationMS,
  builder AS Builder,
FROM test_durations
GROUP BY name, builder
ORDER BY name DESC;
