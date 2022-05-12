// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"time"

	"cloud.google.com/go/bigquery"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

type changeAffectingTest struct {
	Change     *buildbucketpb.GerritChange
	TestStatus string
}

func getChangesAffectingTest(
	ctx context.Context,
	bqClient *bigquery.Client,
	sig failureSignature,
	windowEnd time.Time,
) ([]changeAffectingTest, error) {
	return runQuery[changeAffectingTest](ctx, bqClient, affectedTestResultsQuery,
		map[string]any{
			"test_id": sig.FailedTest,
			// Use a pretty large time window because tryjobs may have run up to
			// 24 hours before the change landed.
			"earliest_time": windowEnd.Add(-48 * time.Hour),
			"latest_time":   windowEnd,
		},
	)
}

// Given a ResultDB test ID, returns a list of changes within the time window
// that affected that test, based on build graph analysis.
const affectedTestResultsQuery = `
WITH
resultdb AS (
	SELECT
		*,
		IF(exported.id LIKE 'build-%', CAST(SUBSTR(exported.id, 7) AS INT64), NULL) AS build_id,
		(SELECT value = "true" FROM UNNEST(tags) WHERE key = 'affected' LIMIT 1) AS affected,
	FROM fuchsia-infra.resultdb.try
),
buildbucket AS (
	SELECT
		*,
		input.gerrit_changes[OFFSET(0)] AS change,
	FROM cr-buildbucket.fuchsia.builds
	WHERE ARRAY_LENGTH(input.gerrit_changes) > 0
)
SELECT
	r.status AS TestStatus,
	b.change AS Change,
FROM
	resultdb AS r
	JOIN buildbucket AS b
	ON b.id = r.build_id
WHERE
	r.test_id = @test_id
	AND affected
	AND r.partition_time > @earliest_time
	AND r.partition_time < @latest_time
`
