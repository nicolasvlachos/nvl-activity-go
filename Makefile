.PHONY: check fuzz
check:
	bash test/check.sh
fuzz:
	go test -run '^$$' -fuzz FuzzCanonical -fuzztime 20s ./activity
	go test -run '^$$' -fuzz FuzzCursor -fuzztime 20s ./activity
	go test -run '^$$' -fuzz FuzzPresent -fuzztime 20s ./activity/present
