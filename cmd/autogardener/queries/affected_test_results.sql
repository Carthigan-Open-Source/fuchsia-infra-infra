-- Copyright 2022 The Fuchsia Authors. All rights reserved.
-- Use of this source code is governed by a BSD-style license that can be
-- found in the LICENSE file.

-- Given a ResultDB test ID, returns a list of changes within a time window
-- that affected that test, based on build graph analysis.
--
-- Input parameters:
--   test_id (string): Name of the test to search for.
--   earliest_time (timestamp): Beginning of the time window.
--   latest_time (timestamp): End of the time window.
--
-- Output columns:
--   Change (GerritChange): Buildbucket-style GerritChange struct identifying
--     the change against which the test ran.
--   TestStatus (string): ResultDB status of the test run (e.g. "PASS", "FAIL",
--     "SKIP").

WITH
  resultdb AS (
    SELECT
      *,
      IF(exported.id LIKE 'build-%', CAST(SUBSTR(exported.id, 7) AS INT64), NULL) AS build_id,
      (SELECT value = 'true' FROM UNNEST(tags) WHERE key = 'affected' LIMIT 1) AS affected,
    FROM `fuchsia-infra.resultdb.try`
  ),
  buildbucket AS (
    SELECT
      *,
      input.gerrit_changes[OFFSET(0)] AS change,
    FROM `cr-buildbucket.fuchsia.builds`
    WHERE ARRAY_LENGTH(input.gerrit_changes) > 0
  )
SELECT
  b.change AS Change,
  r.status AS TestStatus,
FROM
  resultdb AS r
JOIN buildbucket AS b
  ON b.id = r.build_id
WHERE
  r.test_id = @test_id
  AND affected
  AND r.partition_time > @earliest_time
  AND r.partition_time < @latest_time
