// Package logging 按配置初始化进程日志输出。
package logging

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// Output 是日志输出目标。
type Output string

const (
	// OutputConsole 只写标准输出。
	OutputConsole Output = "console"
	// OutputFile 只写文件，并按大小轮转。
	OutputFile Output = "file"
	// OutputBoth 同时写标准输出和文件。
	OutputBoth Output = "both"
)

// Config 是日志初始化参数。
type Config struct {
	// Output 是 console、file 或 both。
	Output Output
	// File 是文件输出路径；Output 为 file/both 时必填。
	File string
	// Level 是 debug、info、warn 或 error。
	Level string
	// MaxSize 是单个日志文件的最大 MB 数。
	MaxSize int
	// MaxBackups 是保留的备份文件数。
	MaxBackups int
	// MaxAge 是备份文件保留天数。
	MaxAge int
	// Compress 表示是否压缩备份文件。
	Compress bool
}

// InitFromViper 从 viper 默认实例读取日志配置并初始化输出。
func InitFromViper() error {
	return Init(Config{
		Output:     Output(viper.GetString("logOutput")),
		File:       viper.GetString("logFile"),
		Level:      viper.GetString("logLevel"),
		MaxSize:    viper.GetInt("logMaxSizeMB"),
		MaxBackups: viper.GetInt("logMaxBackups"),
		MaxAge:     viper.GetInt("logMaxAgeDay"),
		Compress:   viper.GetBool("logCompress"),
	})
}

// Init 初始化标准库 log 的输出目标，供现有 log.Printf 调用直接使用。
func Init(cfg Config) error {
	output := Output(strings.ToLower(strings.TrimSpace(string(cfg.Output))))
	if output == "" {
		output = OutputConsole
	}
	level, err := parseLevel(cfg.Level)
	if err != nil {
		return err
	}
	core, err := newCore(output, cfg, level)
	if err != nil {
		return err
	}
	log.SetOutput(zap.NewStdLog(zap.New(core)).Writer())
	log.SetFlags(0)
	return nil
}

// newCore 根据输出目标构造 zap core。
func newCore(output Output, cfg Config, level zapcore.Level) (zapcore.Core, error) {
	encoder := zapcore.NewConsoleEncoder(zapcore.EncoderConfig{
		TimeKey:      "time",
		LevelKey:     "level",
		CallerKey:    "caller",
		MessageKey:   "msg",
		LineEnding:   zapcore.DefaultLineEnding,
		EncodeLevel:  zapcore.LowercaseLevelEncoder,
		EncodeTime:   zapcore.ISO8601TimeEncoder,
		EncodeCaller: zapcore.ShortCallerEncoder,
	})
	switch output {
	case OutputConsole:
		return zapcore.NewCore(encoder, zapcore.AddSync(os.Stdout), level), nil
	case OutputFile, OutputBoth:
		if cfg.File == "" {
			return nil, fmt.Errorf("logFile is required when logOutput is %s", output)
		}
		if err := os.MkdirAll(filepath.Dir(cfg.File), 0o755); err != nil {
			return nil, fmt.Errorf("create log directory: %w", err)
		}
		file := &lumberjack.Logger{
			Filename:   cfg.File,
			MaxSize:    cfg.MaxSize,
			MaxBackups: cfg.MaxBackups,
			MaxAge:     cfg.MaxAge,
			Compress:   cfg.Compress,
		}
		syncers := []zapcore.WriteSyncer{zapcore.AddSync(file)}
		if output == OutputBoth {
			syncers = append([]zapcore.WriteSyncer{zapcore.AddSync(os.Stdout)}, syncers...)
		}
		return zapcore.NewCore(encoder, zapcore.NewMultiWriteSyncer(syncers...), level), nil
	default:
		return nil, fmt.Errorf("logOutput must be console, file, or both")
	}
}

// parseLevel 把配置中的级别名转换为 zap 级别。
func parseLevel(raw string) (zapcore.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return zapcore.InfoLevel, nil
	case "debug":
		return zapcore.DebugLevel, nil
	case "warn", "warning":
		return zapcore.WarnLevel, nil
	case "error":
		return zapcore.ErrorLevel, nil
	default:
		return zapcore.InfoLevel, fmt.Errorf("logLevel must be debug, info, warn, or error")
	}
}
