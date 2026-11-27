package mcp

// The R1 tools (content; the app's logs grant): spec 5.2.

func r1Tools() []*Tool {
	return []*Tool{
		{Name: "logs_fetch", Title: "Fetch logs", Grant: gLogs, AppArg: true, ReadOnly: true, Budget: 12000,
			Desc: "The app's own log lines (stdout and stderr, its jobs and workers), newest n (default 50, at most 500), " +
				"filtered by since, until, level, worker, or one release (release: the lines from when it was live; deploy: " +
				"that deploy's own activation and pre-flight output). Consecutive duplicates are folded (repeats). Older " +
				"lines: call again with next_cursor (pages go back in time, 5,000 lines at most). Level detection is a " +
				"heuristic. Secrets (credentials in URLs, Authorization and Cookie values, KEY/SECRET/TOKEN/PASSWORD values, " +
				"PEM blocks, JWTs) are masked as [masked:<kind>]: best effort." + descUntrusted,
			Args: logsArgs{}, Data: logsData{}, Run: runLogsFetch},
		{Name: "logs_search", Title: "Search logs", Grant: gLogs, AppArg: true, ReadOnly: true, Budget: 12000,
			Desc: "Lines of the app's log that contain query (a fixed text; regex=true: an extended regular expression; " +
				"ignore_case), how many matched (counted up to 5,000: matched_more), first and last match, matches per " +
				"hour, and the newest n lines. The match runs on the server against the unmasked text; a line whose only " +
				"match is inside a masked secret is neither shown nor counted. 20 searches a minute per app, 5 of them with regex." + descUntrusted,
			Args: searchArgs{}, Data: searchData{}, Run: runLogsSearch},
		{Name: "requests", Title: "Requests", Grant: gLogs, AppArg: true, ReadOnly: true, Budget: 3000,
			Desc: "The app's HTTP requests over the last 15m, 1h or 24h from its request log: total, per minute, the shares " +
				"of 4xx and 5xx, latency percentiles, the 5 paths with most 5xx and the 5 slowest (ids folded to :n, :id)." + descUntrusted,
			Args: requestsArgs{}, Data: requestsData{}, Run: runRequests},
		{Name: "requests_errors", Title: "Failed requests", Grant: gLogs, AppArg: true, ReadOnly: true, Budget: 5000,
			Desc: "The app's failed requests, newest first: time, status, method and path, latency; 5xx only unless include_4xx." + descUntrusted,
			Args: reqErrorsArgs{}, Data: reqErrorsData{}, Run: runRequestsErrors},
		{Name: "errors_list", Title: "Errors", Grant: gLogs, AppArg: true, ReadOnly: true, Budget: 5000,
			Desc: "One list of four kinds, never merged: firing and pending alerts (alert), exception groups of the app's log " +
				"(exception: a stack trace counts once; new: first seen after the live release went live), paths answering " +
				"5xx (http_5xx, from the request log, 24 h at most) and deploys that did not verify (deploy_failed). Firing " +
				"alerts first, then new exceptions, then by last seen. Each has a fingerprint for error_get. Level detection " +
				"is a heuristic; at most 200 groups; 7 days." + descUntrusted,
			Args: errorsListArgs{}, Data: errorsListData{}, Run: runErrorsList},
		{Name: "error_get", Title: "Error detail", Grant: gLogs, AppArg: true, ReadOnly: true, Budget: 8000,
			Desc: "One item of errors_list by its fingerprint: an exception's hourly counts and up to 30 sample lines; a " +
				"path's latency; a failed deploy's history row; an alert's incident. Hints name the next reads." + descUntrusted,
			Args: errorGetArgs{}, Data: errorGetData{}, Run: runErrorGet},
	}
}
