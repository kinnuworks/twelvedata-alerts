#!/bin/sh
# Runs the engine as a child, not as PID 1, so `kill -9` on it works inside the container, and
# relaunches it a tenth of a second later, as a process supervisor would. SIGTERM (a deploy) is passed on.
trap 'kill -TERM "$pid" 2>/dev/null; wait "$pid"; exit 0' TERM INT
while true; do
	/tripwire serve &
	pid=$!
	wait "$pid"
	echo "engine exited with status $?; relaunching"
	sleep 0.1 2>/dev/null || sleep 1 # a pause, so a config error can't spin the CPU
done
