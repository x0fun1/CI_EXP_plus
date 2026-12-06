package main

import "os/exec"

func showStartupError(err error) {
	const script = `on run argv
	display alert "无法启动交传练习室" message (item 1 of argv) as critical
end run`
	_ = exec.Command("/usr/bin/osascript", "-e", script, err.Error()).Run()
}
