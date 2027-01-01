package logger

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/gomsr/atom-xxljob/constants"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type LogResult struct {
	FromLineNum int32  `json:"fromLineNum"`
	ToLineNum   int32  `json:"toLineNum"`
	LogContent  string `json:"logContent"`
	IsEnd       bool   `json:"isEnd"`
}

func Info(ctx context.Context, args ...interface{}) {
	jobMap := ctx.Value("jobParam")
	if jobMap != nil {
		jobParamMap, ok := jobMap.(map[string]map[string]interface{})["logParam"]
		if ok {
			logid, ok := jobParamMap["logId"]
			if ok {
				nowTime := time.Now()

				var buffer bytes.Buffer
				buffer.WriteString(nowTime.Format(constants.DateTimeFormat))
				buffer.WriteString("  [")

				jobName, ok := jobParamMap["jobName"]
				if ok {
					buffer.WriteString(jobName.(string))
				}
				buffer.WriteString("#")
				jobFunc, ok := jobParamMap["jobFunc"]
				if ok {
					buffer.WriteString(jobFunc.(string))
				}
				buffer.WriteString("]-[")

				jobId, ok := jobParamMap["jobId"]
				if ok {
					buffer.WriteString(fmt.Sprintf("jobId:%d", jobId.(int32)))
				}
				buffer.WriteString("]  ")
				if len(args) > 0 {
					for _, arg := range args {
						buffer.WriteString(fmt.Sprintf("%v", arg))
					}
				}
				buffer.WriteString("\r\n")

				logId := logid.(int64)
				// 日志目录按调度时间（logDateTime）划分，跨零点执行的任务
				// 仍写入调度当天目录，对齐 Java XxlJobFileAppender.makeLogFileName。
				logTime := nowTime
				if dt, ok := jobParamMap["logDateTime"].(int64); ok && dt > 0 {
					logTime = time.Unix(dt/1000, 0)
				}
				writeLog(GetLogPath(logTime), fmt.Sprintf("%d", logId)+".log", buffer.String())
			}
		}
	}
}

func GetLogPath(nowTime time.Time) string {
	return constants.BasePath + nowTime.Format(constants.DateFormat)
}

func InitLogPath() error {
	_, err := os.Stat(GetLogPath(time.Now()))
	if err != nil && os.IsNotExist(err) {
		err = os.MkdirAll(constants.BasePath, os.ModePerm)
	}
	if err != nil {
		return err
	}
	return os.MkdirAll(constants.CallbackLogPath, os.ModePerm)
}

func writeLog(logPath, logFile, log string) error {
	if strings.Trim(logFile, " ") != "" {
		fileFullPath := logPath + "/" + logFile
		file, err := os.OpenFile(fileFullPath, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0644)
		if err != nil && os.IsNotExist(err) {
			err = os.MkdirAll(logPath, os.ModePerm)
			if err == nil {
				file, err = os.OpenFile(fileFullPath, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0644)
				if err != nil {
					return err
				}
			}
		}

		if file != nil {
			defer file.Close()
			res, err := file.Write([]byte(log))
			if err != nil {
				return err
			}
			if res <= 0 {
				return errors.New("write log failed")
			}
		}
	}
	return nil
}

// ReadLog reads lines from [fromLineNum, end] and returns the last line number
// included in content (0 when no new lines), mirroring Java
// XxlJobFileAppender#readLog. Missing file returns the Java error message + isEnd=true.
func ReadLog(logDateTim, logId int64, fromLineNum int32) (toLineNum int32, content string, isEnd bool) {
	nowtime := time.Unix(logDateTim/1000, 0)
	fileName := GetLogPath(nowtime) + "/" + fmt.Sprintf("%d", logId) + ".log"
	file, err := os.Open(fileName)
	if err != nil {
		return 0, "readLog fail, logFile not exists", true
	}
	defer file.Close()

	var buffer bytes.Buffer
	currentLine := int32(0)
	rd := bufio.NewReader(file)
	for {
		line, readErr := rd.ReadString('\n')
		if line != "" {
			currentLine++
			if currentLine >= fromLineNum {
				toLineNum = currentLine
				buffer.WriteString(line)
				if !strings.HasSuffix(line, "\n") {
					buffer.WriteString("\n")
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return toLineNum, buffer.String(), false
}

// AppendLog 按调度时间目录向指定 logId 的日志文件追加一行，
// 用于回调上报后补写 joblog（对齐 Java TriggerCallbackThreadHelper#appendCallbackResult）。
func AppendLog(logDateTime, logId int64, content string) {
	if logId < 0 {
		return
	}
	nowTime := time.Now()
	logTime := nowTime
	if logDateTime > 0 {
		logTime = time.Unix(logDateTime/1000, 0)
	}
	line := nowTime.Format(constants.DateTimeFormat) + "  [xxl-job] " + content + "\r\n"
	_ = writeLog(GetLogPath(logTime), fmt.Sprintf("%d", logId)+".log", line)
}

// StartLogClean starts a daily cleanup of expired log directories (mirroring
// Java JobLogFileCleanThreadHelper). Effective only when retentionDays > 0;
// 0 or negative disables cleanup.
// Like CyclicThread, the first cleanup runs immediately at startup, then aligns
// to interval boundaries. The returned function stops the cleanup goroutine.
func StartLogClean(retentionDays int) func() {
	if retentionDays <= 0 {
		return func() {}
	}
	stop := make(chan struct{})
	go func() {
		for {
			cleanExpiredLogs(retentionDays)
			timer := time.NewTimer(untilIntervalBoundary(24 * time.Hour))
			select {
			case <-timer.C:
			case <-stop:
				timer.Stop()
				return
			}
		}
	}()
	return func() { close(stop) }
}

// untilIntervalBoundary 返回到下一个 interval 时间边界的等待时长，
// 对齐 Java CyclicThread(alignTime=true) 的 sleep(interval - now%interval)。
func untilIntervalBoundary(interval time.Duration) time.Duration {
	ms := interval.Milliseconds()
	if ms <= 0 {
		return interval
	}
	return time.Duration(ms-time.Now().UnixMilli()%ms) * time.Millisecond
}

func cleanExpiredLogs(retentionDays int) {
	entries, err := os.ReadDir(constants.BasePath)
	if err != nil {
		return
	}
	today := time.Now().Truncate(24 * time.Hour)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		day, err := time.ParseInLocation(constants.DateFormat, e.Name(), time.Local)
		if err != nil {
			continue
		}
		if today.After(day.AddDate(0, 0, retentionDays)) {
			_ = os.RemoveAll(filepath.Join(constants.BasePath, e.Name()))
		}
	}
}
