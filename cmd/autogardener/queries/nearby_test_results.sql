-- Copyright 2022 The Fuchsia Authors. All rights reserved.
-- Use of this source code is governed by a BSD-style license that can be
-- found in the LICENSE file.

-- Returns CI builds within a time window on which a given test ran.
--
-- TODO(olivernewman): Because this query returns only builds where the test
-- ran, the blamelist analysis won't be correct for tefmocheck tests, which
-- don't appear in the test results when they pass. *Any* commits in or before
-- the first failure will be considered to have a distance of 1.
--
-- Input parameters:
--   test_id (string): Name of the test to search for.
--   earliest_time (timestamp): Beginning of the time window.
--   latest_time (timestamp): End of the time window.
--   repo (string): Only consider builds that triggered on changes to this git
--     repo.
--
-- Output columns:
--   Builder (string): Slash-separated full builder name (e.g.
--     "fuchsia/try/core.x64-release").
--   Failed (bool): Whether the test failed.
--   CommitPosition (int): Index of the commit that triggered the build, within
--     its repository.

WITH
  resultdb AS (
    SELECT
      *,
      IF(exported.id LIKE 'build-%', CAST(SUBSTR(exported.id, 7) AS INT64), NULL) AS build_id,
    FROM
      (
        SELECT * FROM `fuchsia-infra.resultdb.ci`
        UNION ALL
        -- Dev builder test results are kept in a separate table since the data
        -- may be garbage, but the blamelists are very often still useful.
        SELECT * FROM `fuchsia-infra.resultdb.dev`
      )
    WHERE
      test_id = @test_id
      AND partition_time > @earliest_time
      AND partition_time < @latest_time
  ),
  buildbucket AS (
    SELECT
      *,
      CAST(
        CAST(JSON_QUERY(output.properties, '$.integration-revision-count') AS FLOAT64) AS INT64)
        AS commit_position,
      CONCAT(input.gitiles_commit.host, '/', input.gitiles_commit.project) AS repo,
    FROM `cr-buildbucket.fuchsia.builds`
  )
SELECT
  CONCAT(b.builder.project, '/', b.builder.bucket, '/', b.builder.builder) AS Builder,
  NOT r.expected AS Failed,
  b.commit_position AS CommitPosition,
FROM
  resultdb AS r
JOIN (SELECT * FROM buildbucket WHERE commit_position IS NOT NULL) AS b
  ON b.id = r.build_id
WHERE
  b.repo = @repo
ORDER BY b.start_time DESC
