package hub

import "time"

func nowMillis() int64 {
	return time.Now().UnixMilli()
}

func NowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}
