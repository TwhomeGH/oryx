// Copyright (c) 2022-2024 Winlin
//
// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/ioutil"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ossrs/go-oryx-lib/errors"
	"github.com/ossrs/go-oryx-lib/logger"

	// Use v8 because we use Go 1.16+, while v9 requires Go 1.18+
	"github.com/go-redis/redis/v8"
	"github.com/golang-jwt/jwt/v4"
)

// Safe Port
func safePort() int {
	portStr := envRtcListen()
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		// fallback 到預設安全值
		return 8000
	}
	return port
}

// Versions is latest and stable version from Oryx API.
type Versions struct {
	Version string `json:"version"`
	Stable  string `json:"stable"`
	Latest  string `json:"latest"`
}

func (v Versions) String() string {
	return fmt.Sprintf("version=%v, latest=%v, stable=%v", v.Version, v.Latest, v.Stable)
}

// Config is for configuration.
// TODO: FIXME: Should be merged to mgmt.
type Config struct {
	IsDarwin bool
	// Current working directory, at xxx/oryx/platform.
	Pwd string

	Cloud    string
	Region   string
	Source   string
	Registry string

	// Discover by iface.
	ipv4  net.IP
	Iface string

	// The latest and stable version from Oryx API.
	Versions Versions
}

func NewConfig() *Config {
	return &Config{
		ipv4:     net.IPv4zero,
		IsDarwin: runtime.GOOS == "darwin",
		Versions: Versions{
			Version: "v0.0.0",
			Latest:  "v0.0.0",
			Stable:  "v0.0.0",
		},
	}
}

func (v *Config) IPv4() string {
	return v.ipv4.String()
}

func (v *Config) String() string {
	return fmt.Sprintf("darwin=%v, cloud=%v, region=%v, source=%v, registry=%v, iface=%v, ipv4=%v, pwd=%v, "+
		"mgmtPwd=%v, version=%v, latest=%v, stable=%v",
		v.IsDarwin, v.Cloud, v.Region, v.Source, v.Registry, v.Iface, v.IPv4(), v.Pwd, v.Pwd, v.Versions.Version,
		v.Versions.Latest, v.Versions.Stable,
	)
}

func discoverRegion(ctx context.Context) (cloud, region string, err error) {
	if envCloud() == "BT" {
		return "BT", "ap-beijing", nil
	}

	if envCloud() == "BIN" {
		return "BIN", "ap-beijing", nil
	}

	if envCloud() == "AAPANEL" {
		return "AAPANEL", "ap-singapore", nil
	}

	if envCloud() == "DOCKER" {
		return "DOCKER", "ap-beijing", nil
	}

	if envCloud() != "" && envRegion() != "" {
		return envCloud(), envRegion(), nil
	}

	if conf.IsDarwin {
		return "DEV", "ap-beijing", nil
	}

	logger.Tf(ctx, "Initialize start to discover region")

	var wg sync.WaitGroup
	defer wg.Wait()

	discoverCtx, discoverCancel := context.WithCancel(ctx)
	result := make(chan Config, 2)

	wg.Add(1)
	go func() {
		defer wg.Done()

		res, err := http.Get("http://metadata.tencentyun.com/latest/meta-data/placement/region")
		if err != nil {
			logger.Tf(ctx, "Ignore tencent region err %v", err)
			return
		}
		defer res.Body.Close()

		b, err := io.ReadAll(res.Body)
		if err != nil {
			logger.Tf(ctx, "Ignore tencent region err %v", err)
			return
		}

		select {
		case <-discoverCtx.Done():
		case result <- Config{Cloud: "TENCENT", Region: string(b)}:
			discoverCancel()
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()

		// See https://docs.digitalocean.com/reference/api/metadata-api/#operation/getRegion
		res, err := http.Get("http://169.254.169.254/metadata/v1/region")
		if err != nil {
			logger.Tf(ctx, "Ignore do region err %v", err)
			return
		}
		defer res.Body.Close()

		b, err := io.ReadAll(res.Body)
		if err != nil {
			logger.Tf(ctx, "Ignore do region err %v", err)
			return
		}

		select {
		case <-discoverCtx.Done():
		case result <- Config{Cloud: "DO", Region: string(b)}:
			discoverCancel()
		}
	}()

	select {
	case <-ctx.Done():
	case r := <-result:
		return r.Cloud, r.Region, nil
	}
	return
}

func discoverSource(_ context.Context, cloud, region string) (source string, err error) {
	switch cloud {
	case "DEV", "BT", "BIN", "DOCKER":
		return "gitee", nil
	case "DO", "AAPANEL":
		return "github", nil
	}

	for _, r := range []string{
		"ap-guangzhou", "ap-shanghai", "ap-nanjing", "ap-beijing", "ap-chengdu", "ap-chongqing",
	} {
		if strings.HasPrefix(region, r) {
			return "gitee", nil
		}
	}
	return "github", nil
}

func discoverRegistry(_ context.Context, source string) (registry string, err error) {
	if source == "github" {
		return "docker.io", nil
	}
	return "registry.cn-hangzhou.aliyuncs.com", nil
}

func discoverPlatform(ctx context.Context, cloud string) (platform string, err error) {
	switch cloud {
	case "DEV":
		return "dev", nil
	case "DO":
		return "droplet", nil
	case "BT":
		return "bt", nil
	case "BIN":
		return "bin", nil
	case "AAPANEL":
		return "aapanel", nil
	case "DOCKER":
		return "docker", nil
	}

	// Discover CVM or lighthouse.
	res, err := http.Get("http://metadata.tencentyun.com/latest/meta-data/instance-name")
	if err != nil {
		logger.Tf(ctx, "Ignore tencent platform err %v", err)
		return "dev", nil
	}
	defer res.Body.Close()

	b, err := io.ReadAll(res.Body)
	if err != nil {
		logger.Tf(ctx, "Ignore tencent platform err %v", err)
		return "dev", nil
	}

	if strings.Contains(string(b), "-lhins-") {
		return "lighthouse", nil
	}
	return "cvm", nil
}

// Docker container names.
// TODO: FIXME: Remove it.
const srsDockerName = "srs-server"

// Note that we only enable srs-server, never enable srs-dev.
// TODO: FIXME: Remove it.
const srsDevDockerName = "srs-dev"

// Redis keys.
const (
	// For LightHouse information, like region or source.
	SRS_TENCENT_LH = "SRS_TENCENT_LH"
	// For SRS stream status.
	SRS_HP_HLS = "SRS_HP_HLS"
	SRS_LL_HLS = "SRS_LL_HLS"
	// The vhost latency baseline: hash field "mode" = "compat" (default) or "low".
	SRS_LATENCY_MODE = "SRS_LATENCY_MODE"
	// The HLS master switch: hash field "enabled" = "true" (default) or "false".
	SRS_HLS_MASTER = "SRS_HLS_MASTER"
	// For tencent cloud products.
	SRS_TENCENT_CAM = "SRS_TENCENT_CAM"
	SRS_TENCENT_COS = "SRS_TENCENT_COS"
	SRS_TENCENT_VOD = "SRS_TENCENT_VOD"
	// For local record.
	SRS_RECORD_PATTERNS      = "SRS_RECORD_PATTERNS"
	SRS_RECORD_M3U8_WORKING  = "SRS_RECORD_M3U8_WORKING"
	SRS_RECORD_M3U8_ARTIFACT = "SRS_RECORD_M3U8_ARTIFACT"
	// For cloud storage.
	SRS_DVR_PATTERNS      = "SRS_DVR_PATTERNS"
	SRS_DVR_M3U8_WORKING  = "SRS_DVR_M3U8_WORKING"
	SRS_DVR_M3U8_ARTIFACT = "SRS_DVR_M3U8_ARTIFACT"
	// For cloud VoD.
	SRS_VOD_PATTERNS      = "SRS_VOD_PATTERNS"
	SRS_VOD_M3U8_WORKING  = "SRS_VOD_M3U8_WORKING"
	SRS_VOD_M3U8_ARTIFACT = "SRS_VOD_M3U8_ARTIFACT"
	// The cos token and file information for cloud VoD, to upload files.
	SRS_VOD_COS_TOKEN = "SRS_VOD_COS_TOKEN"
	// For stream forwarding by FFmpeg.
	SRS_FORWARD_CONFIG = "SRS_FORWARD_CONFIG"
	// The global forward switch: when "false", all forwarding is paused without changing the
	// per-target enabled preference.
	SRS_FORWARD_ENABLED = "SRS_FORWARD_ENABLED"
	// The fallback slate configuration (timezone, text, offline-stop policy), a JSON string.
	SRS_FORWARD_SLATE    = "SRS_FORWARD_SLATE"
	SRS_FORWARD_TASK     = "SRS_FORWARD_TASK"
	SRS_FORWARD_METRICS  = "SRS_FORWARD_METRICS"
	SRS_FORWARD_SESSIONS = "SRS_FORWARD_SESSIONS"
	// For virtual live channel/stream.
	SRS_VLIVE_CONFIG = "SRS_VLIVE_CONFIG"
	SRS_VLIVE_TASK   = "SRS_VLIVE_TASK"
	// For IP camera live channel/stream.
	SRS_CAMERA_CONFIG = "SRS_CAMERA_CONFIG"
	SRS_CAMERA_TASK   = "SRS_CAMERA_TASK"
	// For transcoding.
	SRS_TRANSCODE_CONFIG = "SRS_TRANSCODE_CONFIG"
	SRS_TRANSCODE_TASK   = "SRS_TRANSCODE_TASK"
	// For transcription.
	SRS_TRANSCRIPT_CONFIG = "SRS_TRANSCRIPT_CONFIG"
	SRS_TRANSCRIPT_TASK   = "SRS_TRANSCRIPT_TASK"
	// For OCR.
	SRS_OCR_CONFIG = "SRS_OCR_CONFIG"
	SRS_OCR_TASK   = "SRS_OCR_TASK"
	// For ASR badword (badcase) filtering.
	SRS_ASR_BADWORD = "SRS_ASR_BADWORD"
	// For SRS stream status.
	// A bounded list of publish/unpublish events for UI diagnostics.
	SRS_STREAM_EVENTS     = "SRS_STREAM_EVENTS"
	SRS_STREAM_PUBLISH_AT = "SRS_STREAM_PUBLISH_AT"
	// Viewer play/stop events are kept apart from publish/unpublish: viewer churn would otherwise
	// evict the lifecycle history the diagnostics page is actually about.
	SRS_STREAM_VIEWER_EVENTS = "SRS_STREAM_VIEWER_EVENTS"
	SRS_STREAM_KICKS         = "SRS_STREAM_KICKS"
	SRS_STREAM_ACTIVE        = "SRS_STREAM_ACTIVE"
	SRS_STREAM_SRT_ACTIVE    = "SRS_STREAM_SRT_ACTIVE"
	SRS_STREAM_RTC_ACTIVE    = "SRS_STREAM_RTC_ACTIVE"
	// For feature statistics.
	SRS_STAT_COUNTER = "SRS_STAT_COUNTER"
	// For container and images.
	SRS_CONTAINER_DISABLED = "SRS_CONTAINER_DISABLED"
	// For live stream and rooms.
	SRS_LIVE_ROOM = "SRS_LIVE_ROOM"
	// For dubbing service.
	SRS_DUBBING_PROJECTS = "SRS_DUBBING_PROJECTS"
	SRS_DUBBING_TASKS    = "SRS_DUBBING_TASKS"
	// About authentication.
	SRS_AUTH_SECRET    = "SRS_AUTH_SECRET"
	SRS_SECRET_PUBLISH = "SRS_SECRET_PUBLISH"
	// For system settings.
	SRS_LOCALE           = "SRS_LOCALE"
	SRS_FIRST_BOOT       = "SRS_FIRST_BOOT"
	SRS_UPGRADING        = "SRS_UPGRADING"
	SRS_UPGRADE_WINDOW   = "SRS_UPGRADE_WINDOW"
	SRS_PLATFORM_SECRET  = "SRS_PLATFORM_SECRET"
	SRS_CACHE_BILIBILI   = "SRS_CACHE_BILIBILI"
	SRS_CACHE_STREAM_FPS = "SRS_CACHE_STREAM_FPS"
	SRS_BEIAN            = "SRS_BEIAN"
	SRS_HTTPS            = "SRS_HTTPS"
	SRS_HTTPS_DOMAIN     = "SRS_HTTPS_DOMAIN"
	SRS_HOOKS            = "SRS_HOOKS"
	SRS_SYS_LIMITS       = "SRS_SYS_LIMITS"
	SRS_SYS_OPENAI       = "SRS_SYS_OPENAI"
)

// GenerateRoomPublishKey to build the redis hashset key from room stream name.
func GenerateRoomPublishKey(roomStreamName string) string {
	return fmt.Sprintf("room-pub-%v", roomStreamName)
}

// Default limit to 5Mbps for virtual live streaming.
const SrsSysLimitsVLive = 5 * 1000

// Default limit to 5Mbps for IP camera streaming.
const SrsSysLimitsCamera = 5 * 1000

// Tencent cloud consts.
const (
	TENCENT_CLOUD_CAM_ENDPOINT = "cam.tencentcloudapi.com"
	TENCENT_CLOUD_VOD_ENDPOINT = "vod.tencentcloudapi.com"
)

// FFprobeSourceType defines the source type of virtual live or camera live,
// which use ffprobe to retrieve information.
type FFprobeSourceType string

const FFprobeSourceTypeUpload FFprobeSourceType = "upload"
const FFprobeSourceTypeFile FFprobeSourceType = "file"
const FFprobeSourceTypeYTDL FFprobeSourceType = "ytdl"
const FFprobeSourceTypeStream FFprobeSourceType = "stream"

// For vLive upload directory.
var dirUploadPath = path.Join(".", "upload")
var dirVLivePath = path.Join(".", "vlive")
var dirDubbingPath = path.Join(".", "dub")

// For Oryx to use the files.
const serverDataDirectory = "/data"

// recordHome is the single source of truth for DVR storage. Every DVR path must be built from it:
// the worker used to join the relative "record" against the process cwd, which wrote outside the
// data volume and failed outright when a stray file named "record" existed in the working
// directory (every on_hls hook then returned 500 "not a directory", silently disabling recording).
const recordHome = serverDataDirectory + "/record"

// The video files allowed to use by Oryx.
var serverAllowVideoFiles []string = []string{".mp4", ".flv", ".ts", ".mkv", ".mov"}

// The audio files allowed to use by Oryx.
var serverAllowAudioFiles []string = []string{".mp3", ".aac", ".m4a"}

// Get the API secret from env.
func envApiSecret() string {
	return os.Getenv("SRS_PLATFORM_SECRET")
}

func envNodeEnv() string {
	return os.Getenv("NODE_ENV")
}

func envMgmtPassword() string {
	return os.Getenv("MGMT_PASSWORD")
}

func envSelfSignedCertificate() string {
	return os.Getenv("AUTO_SELF_SIGNED_CERTIFICATE")
}

func envPlatformListen() string {
	return os.Getenv("PLATFORM_LISTEN")
}

func envCloud() string {
	return os.Getenv("CLOUD")
}

func envNameLookup() string {
	return os.Getenv("NAME_LOOKUP")
}

func envPlatformDocker() string {
	return os.Getenv("PLATFORM_DOCKER")
}

func envCandidate() string {
	return os.Getenv("CANDIDATE")
}

func envMgmtListen() string {
	return os.Getenv("MGMT_LISTEN")
}

func envRegion() string {
	return os.Getenv("REGION")
}

func envSource() string {
	return os.Getenv("SOURCE")
}

func envHttpListen() string {
	return os.Getenv("HTTPS_LISTEN")
}

func envSrtListen() string {
	return os.Getenv("SRT_PORT")
}

func envRtcListen() string {
	return os.Getenv("RTC_PORT")
}

func envLocalRelease() string {
	return os.Getenv("LOCAL_RELEASE")
}

func envKeepFiles() string {
	return os.Getenv("AIT_KEEP_FILES")
}

func envRedisPassword() string {
	return os.Getenv("REDIS_PASSWORD")
}

func envRedisPort() string {
	return os.Getenv("REDIS_PORT")
}

func envRedisHost() string {
	return os.Getenv("REDIS_HOST")
}

func envRedisDatabase() string {
	return os.Getenv("REDIS_DATABASE")
}

func envRtmpPort() string {
	return os.Getenv("RTMP_PORT")
}

func envPublicUrl() string {
	return os.Getenv("PUBLIC_URL")
}

func envBuildPath() string {
	return os.Getenv("BUILD_PATH")
}

func envReactAppLocale() string {
	return os.Getenv("REACT_APP_LOCALE")
}

func envHttpPort() string {
	return os.Getenv("HTTP_PORT")
}

func envRegistry() string {
	return os.Getenv("REGISTRY")
}

func envPath() string {
	return os.Getenv("PATH")
}

func envForwardLimit() string {
	return os.Getenv("SRS_FORWARD_LIMIT")
}

func envTLSSkipVerify() bool {
	return os.Getenv("SRS_TLS_SKIP_VERIFY") == "true"
}

func envVLiveLimit() string {
	return os.Getenv("SRS_VLIVE_LIMIT")
}

func envCameraLimit() string {
	return os.Getenv("SRS_CAMERA_LIMIT")
}

func envGoPprof() string {
	return os.Getenv("GO_PPROF")
}

func envYtdlProxy() string {
	return os.Getenv("YTDL_PROXY")
}

func envTranscriptFixQueueLimit() string {
	return os.Getenv("SRS_TRANSCRIPT_FIX_QUEUE_LIMIT")
}

func envTranscriptOverlayQueueLimit() string {
	return os.Getenv("SRS_TRANSCRIPT_OVERLAY_QUEUE_LIMIT")
}

// rdb is a global redis client object.
var rdb *redis.Client

// InitRdb create and init global rdb, which is a redis client.
func InitRdb() error {
	redisDatabase, err := strconv.Atoi(envRedisDatabase())
	if err != nil {
		return errors.Wrapf(err, "invalid REDIS_DATABASE %v", envRedisDatabase())
	}

	rdb = redis.NewClient(&redis.Options{
		Addr:     fmt.Sprintf("%v:%v", envRedisHost(), envRedisPort()),
		Password: envRedisPassword(),
		DB:       redisDatabase,
	})
	// Count operations by command + key family for the diagnostics panel.
	rdb.AddHook(redisStatsHook{})
	return nil
}

// For platform to build token by jwt.
func createToken(apiSecret string) (expireAt, createAt time.Time, token string, err error) {
	createAt, expireAt = time.Now(), time.Now().Add(365*24*time.Hour)

	claims := struct {
		Version string `json:"v"`
		Nonce   string `json:"nonce"`
		jwt.RegisteredClaims
	}{
		Version: "1.0",
		Nonce:   fmt.Sprintf("%x", rand.Uint64()),
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expireAt),
			IssuedAt:  jwt.NewNumericDate(createAt),
		},
	}

	token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(
		[]byte(apiSecret),
	)
	if err != nil {
		return expireAt, createAt, "", errors.Wrapf(err, "jwt sign")
	}

	return expireAt, createAt, token, nil
}

// Refresh the ipv4 address.
func refreshIPv4(ctx context.Context) error {
	discoverPrivateIPv4 := func(ctx context.Context) (string, net.IP, error) {
		candidates := make(map[string]net.IP)

		ifaces, err := net.Interfaces()
		if err != nil {
			return "", nil, err
		}
		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				return "", nil, err
			}

			for _, addr := range addrs {
				if addr, ok := addr.(*net.IPNet); ok {
					if addr.IP.To4() != nil && !addr.IP.IsLoopback() {
						candidates[iface.Name] = addr.IP
					}
				}
			}
		}

		var bestMatch string
		for name := range candidates {
			if strings.HasPrefix(name, "en") || strings.HasPrefix(name, "eth") {
				bestMatch = name
				break
			}
		}

		if bestMatch == "" {
			for name := range candidates {
				bestMatch = name
				break
			}
		}

		var privateIPv4 net.IP
		if bestMatch != "" {
			if addr, ok := candidates[bestMatch]; ok {
				privateIPv4 = addr
			}
		}

		logger.Tf(ctx, "Refresh ipv4=%v, bestMatch=%v, candidates=%v", privateIPv4, bestMatch, candidates)
		return bestMatch, privateIPv4, nil
	}

	ipv4Ctx, ipv4Cancel := context.WithCancel(context.Background())
	go func() {
		ctx := logger.WithContext(ctx)
		for ctx.Err() == nil {
			if name, ipv4, err := discoverPrivateIPv4(ctx); err != nil {
				logger.Wf(ctx, "ignore ipv4 discover err %v", err)
			} else if name != "" && ipv4 != nil {
				conf.ipv4 = ipv4
				conf.Iface = name
				ipv4Cancel()
			}

			// The ip address might change, so we should always resolve it.
			time.Sleep(time.Duration(60) * time.Second)
		}
	}()

	select {
	case <-ctx.Done():
	case <-ipv4Ctx.Done():
	}

	return nil
}

// setEnvDefault set env key=value if not set.
func setEnvDefault(key, value string) {
	if os.Getenv(key) == "" {
		os.Setenv(key, value)
	}
}

// srsGenerateConfig is to build SRS configuration and reload SRS.
func srsGenerateConfig(ctx context.Context) error {
	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Build the vhost latency baseline (RTMP/HTTP-FLV). "low" enables min_latency + tcp_nodelay;
	// "compat" (default) keeps the stable-throughput baseline.
	latencyConf := []string{"", "# RTMP/HTTP-FLV latency baseline."}
	latencyMode := "compat"
	if v, err := rdb.HGet(ctx, SRS_LATENCY_MODE, "mode").Result(); err != nil && err != redis.Nil {
		return errors.Wrapf(err, "hget %v mode", SRS_LATENCY_MODE)
	} else if v == "low" {
		latencyMode = "low"
	}
	mwLatency := 350
	if latencyMode == "low" {
		latencyConf = append(latencyConf, "min_latency on;", "tcp_nodelay on;")
		mwLatency = 100
	} else {
		latencyConf = append(latencyConf, "min_latency off;", "tcp_nodelay off;")
	}
	// mw_latency is SRS's merged-write batching window: lower flushes sooner (less startup
	// buffering) at the cost of more write overhead.
	latencyConf = append(latencyConf, "",
		"play {",
		"    gop_cache on;",
		"    queue_length 10;",
		fmt.Sprintf("    mw_latency %v;", mwLatency),
		"}")

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Build the High Performance HLS config. HLS is a publisher-side muxer: when enabled every
	// published stream writes segments, so the master switch lets forward-only setups disable it.
	hlsEnabled := "on"
	if v, err := rdb.HGet(ctx, SRS_HLS_MASTER, "enabled").Result(); err != nil && err != redis.Nil {
		return errors.Wrapf(err, "hget %v enabled", SRS_HLS_MASTER)
	} else if v == "false" {
		hlsEnabled = "off"
	}
	hlsConf := []string{
		"",
		"hls {",
		fmt.Sprintf("    enabled %v;", hlsEnabled),
	}
	if hlsLowLatency, err := rdb.HGet(ctx, SRS_LL_HLS, "hlsLowLatency").Result(); err != nil && err != redis.Nil {
		return errors.Wrapf(err, "hget %v hls", SRS_LL_HLS)
	} else {
		if hlsLowLatency != "true" {
			hlsConf = append(hlsConf, []string{
				"    hls_fragment 10;",
				"    hls_window 60;",
			}...)
		} else {
			hlsConf = append(hlsConf, []string{
				"    hls_fragment 2;",
				"    hls_window 16;",
			}...)
		}
	}
	hlsConf = append(hlsConf, []string{
		"    hls_aof_ratio 2.1;",
		"    hls_path ./objs/nginx/html;",
		"    hls_m3u8_file [app]/[stream].m3u8;",
		"    hls_ts_file [app]/[stream]-[seq]-[timestamp].ts;",
		"    hls_wait_keyframe on;",
		"    hls_dispose 15;",
	}...)
	if noHlsCtx, err := rdb.HGet(ctx, SRS_HP_HLS, "noHlsCtx").Result(); err != nil && err != redis.Nil {
		return errors.Wrapf(err, "hget %v hls", SRS_HP_HLS)
	} else if noHlsCtx == "true" {
		hlsConf = append(hlsConf, []string{
			"    hls_ctx off;",
			"    hls_ts_ctx off;",
		}...)
	}
	hlsConf = append(hlsConf, "}")

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Build the config for SRS.
	if true {
		confLines := []string{
			"# !!! Important: This file is produced and maintained by the Oryx, please never modify it.",
		}
		confLines = append(confLines, "", "")

		confData := strings.Join(confLines, "\n")
		fileName := path.Join(conf.Pwd, "containers/data/config/srs.server.conf")
		if f, err := os.OpenFile(fileName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644); err != nil {
			return errors.Wrapf(err, "open file %v", fileName)
		} else {
			defer func() {
				if err := f.Close(); err != nil {
					logger.Wf(ctx, "close file %v, err=%v", fileName, err)
				}
			}()
			if _, err = f.Write([]byte(confData)); err != nil {
				return errors.Wrapf(err, "write file %v with %v", fileName, confData)
			}
		}
	}
	if true {
		confLines := []string{
			"# !!! Important: This file is produced and maintained by the Oryx, please never modify it.",
		}
		confLines = append(confLines, latencyConf...)
		confLines = append(confLines, hlsConf...)
		confLines = append(confLines, "", "")

		confData := strings.Join(confLines, "\n")
		fileName := path.Join(conf.Pwd, "containers/data/config/srs.vhost.conf")
		if f, err := os.OpenFile(fileName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644); err != nil {
			return errors.Wrapf(err, "open file %v", fileName)
		} else {
			defer func() {
				if err := f.Close(); err != nil {
					logger.Wf(ctx, "close file %v, err=%v", fileName, err)
				}
			}()
			if _, err = f.Write([]byte(confData)); err != nil {
				return errors.Wrapf(err, "write file %v with %v", fileName, confData)
			}
		}
	}

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Fetch the reload result, the ID which represents the reload transaction.
	fetchReload := func(_ context.Context) (string, error) {
		// TODO: FIXME: Remove it after SRS merged https://github.com/ossrs/srs/pull/3768
		return time.Now().String(), nil

		/*api := "http://127.0.0.1:1985/api/v1/raw?rpc=reload-fetch"
		req, err := http.NewRequestWithContext(ctx, "GET", api, nil)
		if err != nil {
			return "", errors.Wrapf(err, "reload fetch srs %v", api)
		}

		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", errors.Wrapf(err, "reload srs %v", api)
		}
		defer res.Body.Close()

		b, err := ioutil.ReadAll(res.Body)
		if err != nil {
			return "", errors.Wrapf(err, "read srs %v", api)
		}

		if res.StatusCode != http.StatusOK {
			return "", errors.Errorf("reload srs %v, code=%v, body=%v", api, res.StatusCode, string(b))
		}

		resObj := struct {
			Code int `json:"code"`
			Data struct {
				Err   int    `json:"err"`
				Msg   string `json:"msg"`
				State int    `json:"state"`
				RID   string `json:"rid"`
			} `json:"data"`
		}{}
		if err := json.Unmarshal(b, &resObj); err != nil {
			return "", errors.Wrapf(err, "unmarshal reload id %v", string(b))
		}

		if resObj.Code != 0 || resObj.Data.Err != 0 {
			return "", errors.Errorf("reload srs code=%v, err=%v, invalid %v",
				resObj.Code, resObj.Data.Err, string(b),
			)
		}
		logger.Tf(ctx, "reload fetch srs ok")

		return resObj.Data.RID, nil*/
	}
	reloadID, err := fetchReload(ctx)
	if err != nil {
		return errors.Wrapf(err, "fetch reload id")
	}

	// Reload SRS to apply the new config.
	if true {
		api := "http://" + os.Getenv("SRS_HOST") + ":1985/api/v1/raw?rpc=reload"
		res, err := http.DefaultClient.Get(api)
		if err != nil {
			logger.Tf(ctx, "srs api reload error %v", err)
			return nil
		}
		defer res.Body.Close()

		b, err := ioutil.ReadAll(res.Body)
		if err != nil {
			return errors.Wrapf(err, "read srs %v", api)
		}

		if res.StatusCode != http.StatusOK {
			logger.Tf(ctx, "reload srs %v, code=%v, body=%v", api, res.StatusCode, string(b))
			return nil
		}
		logger.Tf(ctx, "reload submit srs ok")
	}

	// Check reload result.
	for i := 0; i < 10; i++ {
		if newReloadID, err := fetchReload(ctx); err != nil {
			return errors.Wrapf(err, "fetch reload id")
		} else if newReloadID != reloadID {
			logger.Tf(ctx, "reload fetch srs ok")
			return nil
		}

		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}

	return errors.New("reload srs timeout")
}

// nginxGenerateConfig is to build NGINX configuration and reload NGINX.
func nginxGenerateConfig(ctx context.Context) (r0 error) {
	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Build the SSL/TLS config.
	sslConf := []string{}
	if ssl, err := rdb.Get(ctx, SRS_HTTPS).Result(); err != nil && err != redis.Nil {
		return errors.Wrapf(err, "get %v", SRS_HTTPS)
	} else if ssl == "ssl" || ssl == "lets" {
		sslConf = []string{
			"",
			"# For SSL/TLS config.",
			"listen       443 ssl;",
			"listen       [::]:443 ssl;",
			"ssl_certificate /data/config/nginx.crt;",
			"ssl_certificate_key /data/config/nginx.key;",
			"ssl_protocols TLSv1.1 TLSv1.2 TLSv1.3;",
			`add_header Strict-Transport-Security "max-age=0";`,
			"ssl_session_cache shared:SSL:10m;",
			"ssl_session_timeout 10m;",
			"",
		}
	}

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Build the default root.
	// Note that it's been removed, see SRS_HTTP_PROXY.

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Build the upload limit for uploader(vLive).
	uploadLimit := []string{
		"",
		"# Limit for upload file size",
		"client_max_body_size 100g;",
	}

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Build the config for NGINX.
	if true {
		confLines := []string{
			"# !!! Important: This file is produced and maintained by the Oryx, please never modify it.",
		}
		confLines = append(confLines, "", "")

		confData := strings.Join(confLines, "\n")
		fileName := path.Join(conf.Pwd, "containers/data/config/nginx.http.conf")
		if f, err := os.OpenFile(fileName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644); err != nil {
			return errors.Wrapf(err, "open file %v", fileName)
		} else {
			defer func() {
				if err := f.Close(); err != nil && r0 == nil {
					r0 = errors.Wrapf(err, "close file %v", fileName)
				}
			}()
			if _, err = f.Write([]byte(confData)); err != nil {
				return errors.Wrapf(err, "write file %v with %v", fileName, confData)
			}
		}
	}
	if true {
		confLines := []string{
			"# !!! Important: This file is produced and maintained by the Oryx, please never modify it.",
		}
		confLines = append(confLines, uploadLimit...)
		confLines = append(confLines, sslConf...)
		confLines = append(confLines, "", "")

		confData := strings.Join(confLines, "\n")
		fileName := path.Join(conf.Pwd, "containers/data/config/nginx.server.conf")
		if f, err := os.OpenFile(fileName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644); err != nil {
			return errors.Wrapf(err, "open file %v", fileName)
		} else {
			defer func() {
				if err := f.Close(); err != nil && r0 == nil {
					r0 = errors.Wrapf(err, "close file %v", fileName)
				}
			}()
			if _, err = f.Write([]byte(confData)); err != nil {
				return errors.Wrapf(err, "write file %v with %v", fileName, confData)
			}
		}
	}

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	// Reload NGINX to apply the new config.
	reloadNginx := func(ctx context.Context) (r0 error) {
		defer certManager.ReloadCertificate(ctx)

		if conf.IsDarwin {
			logger.T(ctx, "ignore reload nginx on darwin")
			return nil
		}

		fileName := path.Join(conf.Pwd, fmt.Sprintf("containers/data/signals/nginx.reload.%v",
			time.Now().UnixNano()/int64(time.Millisecond),
		))
		if f, err := os.OpenFile(fileName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644); err != nil {
			return errors.Wrapf(err, "open file %v", fileName)
		} else {
			defer func() {
				if err := f.Close(); err != nil && r0 == nil {
					r0 = errors.Wrapf(err, "close file %v", fileName)
				}
			}()
			msg := fmt.Sprintf("Oryx reload Nginx at %v\n", time.Now().Format(time.RFC3339))
			if _, err = f.Write([]byte(msg)); err != nil {
				return errors.Wrapf(err, "write file %v", fileName)
			}
		}
		return nil
	}

	if err := reloadNginx(ctx); err != nil {
		return errors.Wrapf(err, "reload nginx")
	}
	logger.Tf(ctx, "NGINX: Refresh nginx conf ok")

	return nil
}

// buildVodM3u8 go generate dynamic m3u8.
func buildVodM3u8(
	_ context.Context, metadata *M3u8VoDArtifact, absUrl bool, domain string, useKey bool, prefix string,
) (
	contentType, m3u8Body string, duration float64, err error,
) {
	if metadata == nil {
		err = errors.New("no m3u8 metadata")
		return
	}
	if metadata.UUID == "" {
		err = errors.Errorf("no uuid of %v", metadata.String())
		return
	}
	if len(metadata.Files) == 0 {
		err = errors.Errorf("no files of %v", metadata.String())
		return
	}
	if absUrl && metadata.Bucket == "" {
		err = errors.Errorf("no bucket of %v", metadata.String())
		return
	}
	if absUrl && metadata.Region == "" {
		err = errors.Errorf("no region of %v", metadata.String())
		return
	}

	for _, file := range metadata.Files {
		duration += file.Duration
	}

	m3u8 := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		"#EXT-X-ALLOW-CACHE:YES",
		"#EXT-X-PLAYLIST-TYPE:VOD",
		fmt.Sprintf("#EXT-X-TARGETDURATION:%v", math.Ceil(duration)),
		"#EXT-X-MEDIA-SEQUENCE:0",
	}
	for index, file := range metadata.Files {
		// TODO: FIXME: Identify discontinuity by callback.
		if index < len(metadata.Files)-2 {
			next := metadata.Files[index+1]
			if file.SeqNo+1 != next.SeqNo {
				m3u8 = append(m3u8, "#EXT-X-DISCONTINUITY")
			}
		}

		m3u8 = append(m3u8, fmt.Sprintf("#EXTINF:%.2f, no desc", file.Duration))

		var tsURL string
		if absUrl {
			if domain != "" {
				tsURL = fmt.Sprintf("https://%v/%v", domain, file.Key)
			} else {
				tsURL = fmt.Sprintf("https://%v.cos.%v.myqcloud.com/%v", metadata.Bucket, metadata.Region, file.Key)
			}
		} else {
			if useKey {
				tsURL = fmt.Sprintf("%v%v", prefix, file.Key)
			} else {
				tsURL = fmt.Sprintf("%v%v.ts", prefix, file.TsID)
			}
		}
		m3u8 = append(m3u8, tsURL)
	}
	m3u8 = append(m3u8, "#EXT-X-ENDLIST")

	contentType = "application/vnd.apple.mpegurl"
	m3u8Body = strings.Join(m3u8, "\n")
	return
}

// buildVodM3u8ForLocal go generate dynamic m3u8.
func buildVodM3u8ForLocal(
	_ context.Context, tsFiles []*TsFile, useKey bool, prefix string,
) (
	contentType, m3u8Body string, duration float64, err error,
) {
	if len(tsFiles) == 0 {
		err = errors.Errorf("no files")
		return
	}

	for _, file := range tsFiles {
		duration += file.Duration
	}

	m3u8 := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		"#EXT-X-ALLOW-CACHE:YES",
		"#EXT-X-PLAYLIST-TYPE:VOD",
		fmt.Sprintf("#EXT-X-TARGETDURATION:%v", math.Ceil(duration)),
		"#EXT-X-MEDIA-SEQUENCE:0",
	}
	for index, file := range tsFiles {
		// TODO: FIXME: Identify discontinuity by callback.
		if index < len(tsFiles)-2 {
			next := tsFiles[index+1]
			if file.SeqNo+1 != next.SeqNo {
				m3u8 = append(m3u8, "#EXT-X-DISCONTINUITY")
			}
		}

		m3u8 = append(m3u8, fmt.Sprintf("#EXTINF:%.2f, no desc", file.Duration))

		var tsURL string
		if useKey {
			tsURL = fmt.Sprintf("%v%v", prefix, file.Key)
		} else {
			tsURL = fmt.Sprintf("%v%v.ts", prefix, file.TsID)
		}
		m3u8 = append(m3u8, tsURL)
	}
	m3u8 = append(m3u8, "#EXT-X-ENDLIST")

	contentType = "application/vnd.apple.mpegurl"
	m3u8Body = strings.Join(m3u8, "\n")
	return
}

// buildLiveM3u8ForLocal go generate dynamic m3u8.
func buildLiveM3u8ForLocal(
	_ context.Context, tsFiles []*TsFile, useKey bool, prefix string,
) (
	contentType, m3u8Body string, duration float64, err error,
) {
	if len(tsFiles) == 0 {
		err = errors.Errorf("no files")
		return
	}

	for _, file := range tsFiles {
		duration = math.Max(duration, file.Duration)
	}

	first := tsFiles[0]

	m3u8 := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		fmt.Sprintf("#EXT-X-MEDIA-SEQUENCE:%v", first.SeqNo),
		fmt.Sprintf("#EXT-X-TARGETDURATION:%v", math.Ceil(duration)),
	}
	for index, file := range tsFiles {
		// TODO: FIXME: Identify discontinuity by callback.
		if index < len(tsFiles)-2 {
			next := tsFiles[index+1]
			if file.SeqNo+1 != next.SeqNo {
				m3u8 = append(m3u8, "#EXT-X-DISCONTINUITY")
			}
		}

		m3u8 = append(m3u8, fmt.Sprintf("#EXTINF:%.2f, no desc", file.Duration))

		var tsURL string
		if useKey {
			tsURL = fmt.Sprintf("%v%v", prefix, file.Key)
		} else {
			tsURL = fmt.Sprintf("%v%v.ts", prefix, file.TsID)
		}
		m3u8 = append(m3u8, tsURL)
	}

	contentType = "application/vnd.apple.mpegurl"
	m3u8Body = strings.Join(m3u8, "\n")
	return
}

// buildLiveM3u8ForVariantCC go generate variant m3u8 with CC(Closed Caption).
func buildLiveM3u8ForVariantCC(
	_ context.Context, bitrate int64, lang, stream, subtitles string,
) (contentType, m3u8Body string, err error) {
	m3u8 := []string{
		"#EXTM3U",
		fmt.Sprintf(
			`#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="Subtitle-%v",LANGUAGE="%v",DEFAULT=YES,AUTOSELECT=YES,FORCED=NO,URI="%v"`,
			strings.ToUpper(lang), lang, subtitles,
		),
		fmt.Sprintf(`#EXT-X-STREAM-INF:BANDWIDTH=%v,SUBTITLES="subs"`, bitrate),
		stream,
	}

	contentType = "application/vnd.apple.mpegurl"
	m3u8Body = strings.Join(m3u8, "\n")
	return
}

// slicesContains is a function to check whether elem in arr.
func slicesContains(arr []string, elem string) bool {
	for _, e := range arr {
		if e == elem {
			return true
		}
	}
	return false
}

// TsFile is a ts file object.
type TsFile struct {
	// The identify key of TS file, renamed local ts path or COS key, format is record/{m3u8UUID}/{tsID}.ts
	// For example, record/3ECF0239-708C-42E4-96E1-5AE935C6E6A9/5B7B5C03-8DB4-4ABA-AAF3-CB55902CF177.ts
	// For example, 3ECF0239-708C-42E4-96E1-5AE935C6E6A9/5B7B5C03-8DB4-4ABA-AAF3-CB55902CF177.ts
	// Note that for DVR and VoD, the key is key of COS bucket object.
	// Note that for RECORD, the key is the final ts file path.
	// Note that for Transcript, the key is not used.
	Key string `json:"key,omitempty"`
	// The TS local ID, a uuid string, such as 5B7B5C03-8DB4-4ABA-AAF3-CB55902CF177
	TsID string `json:"tsid,omitempty"`
	// The TS local file, format is record/:uuid.ts, such as record/5B7B5C03-8DB4-4ABA-AAF3-CB55902CF177.ts
	File string `json:"tsfile,omitempty"`
	// The TS url, generated by SRS, such as live/livestream/2015-04-23/01/476584165.ts
	URL string `json:"url,omitempty"`
	// The seqno of TS, generated by SRS, such as 100
	SeqNo uint64 `json:"seqno,omitempty"`
	// The duration of TS in seconds, generated by SRS, such as 9.36
	Duration float64 `json:"duration,omitempty"`
	// The size of TS file in bytes, such as 1934897
	Size uint64 `json:"size,omitempty"`
}

func (v *TsFile) String() string {
	return fmt.Sprintf("key=%v, id=%v, url=%v, seqno=%v, duration=%v, size=%v, file=%v",
		v.Key, v.TsID, v.URL, v.SeqNo, v.Duration, v.Size, v.File,
	)
}

// Adjust ts packet's continuity_counter by previous ts segment.
func (v *TsFile) AdjustCC(previousTSCC map[uint16]uint8) (map[uint16]uint8, error) {
	const BUF_SIZE = 188
	const TS_VIDEO_AVC_PID = 256
	const TS_AUDIO_AAC_PID = 257
	const TS_AUDIO_MP3_PID = 258

	tmpFileName := v.File + ".tmp"

	err := func() error {
		file, err := os.Open(v.File)
		if err != nil {
			return err
		}
		defer file.Close()

		tmpFile, err := os.Create(tmpFileName)
		if err != nil {
			return err
		}
		defer tmpFile.Close()

		buffer := make([]byte, BUF_SIZE)

		for {
			bytesRead, err := file.Read(buffer)
			if err != nil {
				if err == io.EOF {
					return nil
				}

				return err
			}

			if bytesRead != BUF_SIZE {
				return errors.Errorf("Read TS packet with size %v", bytesRead)
			}

			if syncByte := buffer[0]; syncByte != 0x47 {
				return errors.Errorf("TS packet sync byte is not 0x47")
			}

			// transport_error_indicator := uint8(buffer[1] & 0x80 >> 7)
			// payload_unit_start_indicator := uint8(buffer[1] & 0x40 >> 6)
			// transport_priority := uint8(buffer[1] & 0x20 >> 5)
			pid := uint16(buffer[1]&0x1f)<<8 + uint16(buffer[2])
			// transport_scrambling_control := uint8(buffer[3] & 0xC0 >> 6)
			adaptationFieldControl := uint8(buffer[3] & 0x30 >> 4)
			continuityCounter := uint8(buffer[3] & 0x0f)

			// check whether ts packet has payload: adaptationFieldControl == 01 or 11
			hasPayload := (adaptationFieldControl & 0x01) == 1
			isAVPid := pid == TS_VIDEO_AVC_PID || pid == TS_AUDIO_AAC_PID || pid == TS_AUDIO_MP3_PID
			if hasPayload && isAVPid {
				if counter, hasKey := previousTSCC[pid]; hasKey {
					if continuityCounter != counter+1 {
						continuityCounter = counter + 1
						if continuityCounter > 15 {
							continuityCounter = 0
						}

						buffer[3] = (buffer[3] & 0xf0) | continuityCounter
					}

					previousTSCC[pid] = continuityCounter
				} else {
					previousTSCC[pid] = continuityCounter
				}
			}

			if _, err := tmpFile.Write(buffer); err != nil {
				return err
			}
		}
	}()

	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(tmpFileName); err != nil {
		return nil, err
	}

	if err := os.Rename(tmpFileName, v.File); err != nil {
		return nil, err
	}

	return previousTSCC, nil
}

// M3u8VoDArtifact is a HLS VoD object. Because each Dvr/Vod/RecordM3u8Stream might be DVR to many VoD file,
// each is an M3u8VoDArtifact. For example, when user publish live/livestream, there is a Dvr/Vod/RecordM3u8Stream and
// M3u8VoDArtifact, then user unpublish stream and after some seconds a VoD file is generated by M3u8VoDArtifact. Then
// if user republish the stream, there will be a new M3u8VoDArtifact to DVR the stream.
type M3u8VoDArtifact struct {
	// Number of ts files.
	NN int `json:"nn"`
	// The last update time.
	Update string `json:"update"`
	// The uuid of M3u8VoDArtifact, generated by worker, such as 3ECF0239-708C-42E4-96E1-5AE935C6E6A9
	UUID string `json:"uuid"`
	// The url of m3u8, generated by SRS, such as live/livestream/live.m3u8
	M3u8URL string `json:"m3u8_url"`

	// The vhost of stream, generated by SRS, such as video.test.com
	Vhost string `json:"vhost"`
	// The app of stream, generated by SRS, such as live
	App string `json:"app"`
	// The name of stream, generated by SRS, such as livestream
	Stream string `json:"stream"`

	// TODO: FIXME: It's a typo progress.
	// The Record is processing, use local m3u8 address to preview or download.
	Processing bool `json:"progress"`
	// The done time.
	Done string `json:"done"`
	// The ts files of this m3u8.
	Files []*TsFile `json:"files"`

	// For DVR only.
	// The COS bucket name.
	Bucket string `json:"bucket"`
	// The COS bucket region.
	Region string `json:"region"`

	// For VoD only.
	// The file ID generated by VoD commit.
	FileID   string `json:"fileId"`
	MediaURL string `json:"mediaUrl"`
	// The remux task of VoD.
	Definition uint64 `json:"definition"`
	TaskID     string `json:"taskId"`
	// The remux task result.
	Task *VodTaskArtifact `json:"taskObj"`
}

func (v *M3u8VoDArtifact) String() string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("uuid=%v, done=%v, update=%v, processing=%v, files=%v",
		v.UUID, v.Done, v.Update, v.Processing, len(v.Files),
	))
	if v.Bucket != "" {
		sb.WriteString(fmt.Sprintf(", bucket=%v", v.Bucket))
	}
	if v.Region != "" {
		sb.WriteString(fmt.Sprintf(", region=%v", v.Region))
	}
	if v.FileID != "" {
		sb.WriteString(fmt.Sprintf(", fileId=%v", v.FileID))
	}
	if v.MediaURL != "" {
		sb.WriteString(fmt.Sprintf(", mediaUrl=%v", v.MediaURL))
	}
	if v.Definition != 0 {
		sb.WriteString(fmt.Sprintf(", definition=%v", v.Definition))
	}
	if v.TaskID != "" {
		sb.WriteString(fmt.Sprintf(", taskId=%v", v.TaskID))
	}
	if v.Task != nil {
		sb.WriteString(fmt.Sprintf(", task=(%v)", v.Task.String()))
	}
	return sb.String()
}

// VodTaskArtifact is the final artifact for remux task.
type VodTaskArtifact struct {
	URL      string  `json:"url"`
	Bitrate  int64   `json:"bitrate"`
	Height   int32   `json:"height"`
	Width    int32   `json:"width"`
	Size     int64   `json:"size"`
	Duration float64 `json:"duration"`
	MD5      string  `json:"md5"`
}

func (v *VodTaskArtifact) String() string {
	return fmt.Sprintf("url=%v", v.URL)
}

// SrsOnHlsMessage is the SRS on_hls callback message.
type SrsOnHlsMessage struct {
	// Must be on_hls
	Action SrsAction `json:"action,omitempty"`
	// The ts file path, such as ./objs/nginx/html/live/livestream/2015-04-23/01/476584165.ts
	File string `json:"file,omitempty"`
	// The duration of ts file, in seconds, such as 9.36
	Duration float64 `json:"duration,omitempty"`
	// The url of m3u8, such as live/livestream/live.m3u8
	M3u8URL string `json:"m3u8_url,omitempty"`
	// The sequence number of ts, such as 100
	SeqNo uint64 `json:"seq_no,omitempty"`

	// The vhost of stream, generated by SRS, such as video.test.com
	Vhost string `json:"vhost,omitempty"`
	// The app of stream, generated by SRS, such as live
	App string `json:"app,omitempty"`
	// The name of stream, generated by SRS, such as livestream
	Stream string `json:"stream,omitempty"`

	// The TS url, generated by SRS, such as live/livestream/2015-04-23/01/476584165.ts
	URL string `json:"url,omitempty"`
}

func (v *SrsOnHlsMessage) String() string {
	return fmt.Sprintf("action=%v, file=%v, duration=%v, seqno=%v, m3u8_url=%v, vhost=%v, "+
		"app=%v, stream=%v, url=%v",
		v.Action, v.File, v.Duration, v.SeqNo, v.M3u8URL, v.Vhost, v.App, v.Stream, v.URL,
	)
}

// SrsOnHlsObject contains a SrsOnHlsMessage and a local TsFile.
type SrsOnHlsObject struct {
	Msg    *SrsOnHlsMessage `json:"msg"`
	TsFile *TsFile          `json:"tsfile"`
}

func (v *SrsOnHlsObject) String() string {
	return fmt.Sprintf("msg(%v), ts(%v)", v.Msg.String(), v.TsFile.String())
}

// VodTranscodeTemplate is the transcode template for VoD.
type VodTranscodeTemplate struct {
	// In query template API, it's string. See https://cloud.tencent.com/document/product/266/33769
	// In remux task API, it's integer. See https://cloud.tencent.com/document/product/266/33427
	Definition string `json:"definition"`
	Name       string `json:"name"`
	Comment    string `json:"comment"`
	Container  string `json:"container"`
	Update     string `json:"update"`
}

func (v *VodTranscodeTemplate) String() string {
	return fmt.Sprintf("definition=%v, name=%v, comment=%v, container=%v, update=%v",
		v.Definition, v.Name, v.Comment, v.Container, v.Update,
	)
}

// SrsStream is a stream in SRS.
type SrsStream struct {
	Vhost  string `json:"vhost,omitempty"`
	App    string `json:"app,omitempty"`
	Stream string `json:"stream,omitempty"`
	Param  string `json:"param,omitempty"`

	Server string `json:"server_id,omitempty"`
	Client string `json:"client_id,omitempty"`
	IP     string `json:"ip,omitempty"`

	Update string `json:"update,omitempty"`
}

func (v *SrsStream) String() string {
	return fmt.Sprintf("vhost=%v, app=%v, stream=%v, param=%v, server=%v, client=%v, update=%v",
		v.Vhost, v.App, v.Stream, v.Param, v.Server, v.Client, v.Update,
	)
}

func (v *SrsStream) StreamURL() string {
	streamURL := fmt.Sprintf("%v/%v/%v", v.Vhost, v.App, v.Stream)
	if v.Vhost == "__defaultVhost__" {
		streamURL = fmt.Sprintf("%v/%v", v.App, v.Stream)
	}
	return streamURL
}

func (v *SrsStream) IsSRT() bool {
	return strings.Contains(v.Param, "upstream=srt")
}

func (v *SrsStream) IsRTC() bool {
	return strings.Contains(v.Param, "upstream=rtc")
}

// ParseBody read the body from r, and unmarshal JSON to v.
func ParseBody(ctx context.Context, r io.ReadCloser, v interface{}) error {
	b, err := ioutil.ReadAll(r)
	if err != nil {
		return errors.Wrapf(err, "read body")
	}
	defer r.Close()

	if len(b) == 0 {
		return nil
	}

	if err := json.Unmarshal(b, v); err != nil {
		return errors.Wrapf(err, "json unmarshal %v", string(b))
	}

	return nil
}

// Authenticate check by Bearer or token.
// If use bearer secret, there is the header Authorization: Bearer {apiSecret}.
// If use token, there is a JWT token which is signed by apiSecret.
func Authenticate(ctx context.Context, apiSecret, token string, header http.Header) error {
	// Check system api secret.
	if apiSecret == "" {
		return errors.New("no api secret")
	}

	// Should use bearer secret or token.
	authorization := header.Get("Authorization")
	if authorization == "" && token == "" {
		return errors.New("no Authorization or token")
	}

	// Verify bearer secret first.
	if authorization != "" {
		parseBearerToken := func(authorization string) (string, error) {
			authParts := strings.Split(authorization, " ")
			if len(authParts) != 2 || strings.ToLower(authParts[0]) != "bearer" {
				return "", errors.New("Invalid Authorization format")
			}

			return authParts[1], nil
		}

		authSecret, err := parseBearerToken(authorization)
		if err != nil {
			return errors.Wrapf(err, "parse bearer token")
		}

		if authSecret != apiSecret {
			return errors.New("invalid bearer token")
		}
		return nil
	}

	// Verify token first, @see https://www.npmjs.com/package/jsonwebtoken#errors--codes
	// See https://pkg.go.dev/github.com/golang-jwt/jwt/v4#example-Parse-Hmac
	if _, err := jwt.Parse(token, func(token *jwt.Token) (interface{}, error) {
		return []byte(apiSecret), nil
	}); err != nil {
		return errors.Wrapf(err, "verify token %v", token)
	}

	return nil
}

// ChooseNotEmpty choose the first not empty string.
func ChooseNotEmpty(strings ...string) string {
	for _, str := range strings {
		if str != "" {
			return str
		}
	}
	return ""
}

// RebuildStreamURL rebuild the stream URL, escape username and password in URL.
func RebuildStreamURL(rawURL string) (*url.URL, error) {
	// If parse success, for example, no special chars in username and password, return the URL.
	// If host not parsed, we also try to rebuild the stream URL then parse it.
	if r0, err := url.Parse(rawURL); err == nil {
		isSRT := r0.Scheme == "srt"
		hostIsInvalid := r0.Host == ""
		pathIsInvalid := r0.Path == "" && r0.RequestURI() != "/"
		if isSRT || (!hostIsInvalid && !pathIsInvalid) {
			return r0, err
		}
	}

	// Only compatible with schema://username:password@hostport/path?query#fragment
	schema, u, _ := strings.Cut(rawURL, "://")
	u2, pathQueryFragment, _ := strings.Cut(u, "/")

	hostport, u3 := u2, u2
	if index := strings.LastIndex(u2, "@"); index >= 0 {
		hostport = u2[index+1:]
		u3 = u2[:index]
	}

	username, password, _ := strings.Cut(u3, ":")
	userInfo := url.UserPassword(username, password)

	var sb strings.Builder
	// Always has schema.
	sb.WriteString(schema)
	sb.WriteString("://")
	// Escape the user information.
	if ui := userInfo.String(); ui != "" {
		sb.WriteString(ui)
		sb.WriteString("@")
	}
	// Raw host port and parameters.
	sb.WriteString(hostport)
	if pathQueryFragment != "" {
		sb.WriteString("/")
		sb.WriteString(pathQueryFragment)
	}

	if r0, err := url.Parse(sb.String()); err == nil {
		return r0, err
	}

	// Fallback to system URL parser.
	return url.Parse(rawURL)
}

// ProbeTCPServer does a fast TCP dial to the server in rawURL, to fail fast with a clear
// reason before starting a costly process such as FFmpeg. Supported schemes and their
// default ports follow FFmpeg: rtmp 1935, rtmps 443, srt 9710. If the URL is not one of
// them or fails to parse, skip the probe with nil, because it should not block forwarding.
func ProbeTCPServer(ctx context.Context, rawURL string, timeout time.Duration) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}

	var defaultPort string
	switch u.Scheme {
	case "rtmp":
		defaultPort = "1935"
	case "rtmps":
		defaultPort = "443"
	case "srt":
		defaultPort = "9710"
	default:
		return nil
	}

	port := u.Port()
	if port == "" {
		port = defaultPort
	}
	addr := net.JoinHostPort(u.Hostname(), port)

	d := &net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return errors.Wrapf(err, "probe %v tcp connect %v", rawURL, addr)
	}
	if err = conn.Close(); err != nil {
		return errors.Wrapf(err, "probe %v close %v", rawURL, addr)
	}

	return nil
}

// NormalizeRTMPConfig splits a full RTMP(S) ingest URL pasted into the Server field into
// Server (scheme://host/app) and Secret (the playpath / stream key), so users can paste
// the URL as-is from platforms like Kick or AWS IVS. Only applied when the Secret is empty
// and the Server is a valid rtmp(s) URL with both an app and a playpath; otherwise the
// inputs are returned unchanged. For RTMP the first path segment is the app and the rest
// is the playpath, e.g. rtmp(s)://host/app/foo/bar -> server=host/app, secret=foo/bar.
func NormalizeRTMPConfig(server, secret string) (string, string) {
	if secret != "" {
		return server, secret
	}

	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "rtmp" && u.Scheme != "rtmps") {
		return server, secret
	}

	path := strings.TrimPrefix(u.Path, "/")
	index := strings.Index(path, "/")
	if index <= 0 {
		return server, secret
	}
	app, stream := path[:index], path[index+1:]
	if app == "" || stream == "" {
		return server, secret
	}

	rebuiltServer := fmt.Sprintf("%v://%v/%v", u.Scheme, u.Host, app)
	if u.RawQuery != "" {
		stream += "?" + u.RawQuery
	}
	return rebuiltServer, stream
}

// CheckRTMPOutputURL checks the output URL of an FFmpeg push, to fail fast with a clear
// reason when the RTMP(S) URL is missing the app path. For RTMP, the URL must be
// rtmp(s)://host/app/stream, otherwise FFmpeg parses the single path segment as the app
// name and publishes an empty stream, which platforms like AWS IVS/Kick reject with a
// cryptic error (e.g. ffmpeg exit status 251). Only checks rtmp and rtmps schemes, other
// schemes such as srt are skipped because they have no app/stream path.
func CheckRTMPOutputURL(outputURL string) error {
	u, err := url.Parse(outputURL)
	if err != nil {
		return errors.Wrapf(err, "parse %v", outputURL)
	}

	switch u.Scheme {
	case "rtmp", "rtmps":
	default:
		return nil
	}

	// The path must contain at least an app and a playpath, i.e. /app/stream, otherwise
	// FFmpeg would take the only segment as the app and publish an empty stream name.
	segments := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segments) < 2 || segments[1] == "" {
		return errors.Errorf("invalid output url=%v, no app path: RTMP URL must be rtmp(s)://host/app/stream. "+
			"Platforms like AWS IVS/Kick give a host-only ingest server, append /app to the server field, "+
			"or paste the full ingest URL into the server field with an empty secret to split it automatically", outputURL)
	}

	return nil
}

// httpAllowCORS allow CORS for HTTP request.
// Note that we always enable CROS because we enable HTTP cache.
func httpAllowCORS(w http.ResponseWriter, _ *http.Request) {
	// SRS does not need cookie or credentials, so we disable CORS credentials, and use * for CORS origin,
	// headers, expose headers and methods.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	// See https://developer.mozilla.org/en-US/docs/Web/HTTP/Headers/Access-Control-Allow-Headers
	w.Header().Set("Access-Control-Allow-Headers", "*")
	// See https://developer.mozilla.org/en-US/docs/Web/HTTP/Headers/Access-Control-Allow-Methods
	w.Header().Set("Access-Control-Allow-Methods", "*")
	// See https://developer.mozilla.org/en-US/docs/Web/HTTP/Headers/Access-Control-Expose-Headers
	w.Header().Set("Access-Control-Expose-Headers", "*")
	// https://stackoverflow.com/a/24689738/17679565
	// https://developer.mozilla.org/en-US/docs/Web/HTTP/Headers/Access-Control-Allow-Credentials
	w.Header().Set("Access-Control-Allow-Credentials", "true")
}

// httpCreateProxy create a reverse proxy for target URL.
func httpCreateProxy(targetURL string, modifyResponses ...func(resp *http.Response) error) (*httputil.ReverseProxy, error) {
	target, err := url.Parse(targetURL)
	if err != nil {
		return nil, errors.Wrapf(err, "parse backend %v", targetURL)
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ModifyResponse = func(resp *http.Response) error {
		// We will set the server field.
		resp.Header.Del("Server")

		// We will set the CORS headers.
		resp.Header.Del("Access-Control-Allow-Origin")
		resp.Header.Del("Access-Control-Allow-Headers")
		resp.Header.Del("Access-Control-Allow-Methods")
		resp.Header.Del("Access-Control-Expose-Headers")
		resp.Header.Del("Access-Control-Allow-Credentials")

		// Not used right now.
		resp.Header.Del("Access-Control-Request-Private-Network")

		// Run optional body modifiers, e.g. rewriting the SDP port.
		for _, modifyResponse := range modifyResponses {
			if modifyResponse == nil {
				continue
			}
			if err := modifyResponse(resp); err != nil {
				return errors.Wrapf(err, "modify response")
			}
		}

		return nil
	}

	return proxy, nil
}

// modifySdpRtcPort rewrites the RTC candidate port in a WHIP/WHEP SDP
// response. SDP is protocol data (Content-Type: application/sdp, never
// HTML), and the replacement port is a validated integer from safePort().
func modifySdpRtcPort(resp *http.Response) error {
	// Only rewrite a successful SDP response.
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "sdp") {
		return nil
	}
	port := safePort()
	if port == 8000 {
		return nil
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	resp.Body.Close()
	sdp := bytes.ReplaceAll(body, []byte(" 8000 "), []byte(fmt.Sprintf(" %v ", port)))
	resp.Body = io.NopCloser(bytes.NewReader(sdp))
	resp.ContentLength = int64(len(sdp))

	return nil
}

// FFprobeFormat is the format object in ffprobe response.
type FFprobeFormat struct {
	// The start time in seconds.
	Starttime string `json:"start_time"`
	// The duration in seconds.
	Duration string `json:"duration"`
	// The bitrate in bps.
	Bitrate string `json:"bit_rate"`
	// The number of streams in file. Note that there might be audio, video, and data stream,
	// so if the streams is 2, it may indicate audio+video, video+data, or audio+data.
	Streams int32 `json:"nb_streams"`
	// The probe score, which indicates the confidence of the format detection.
	Score int32 `json:"probe_score"`
	// Whether has video stream.
	HasVideo bool `json:"has_video"`
	// Whether has audio stream.
	HasAudio bool `json:"has_audio"`
}

func (v *FFprobeFormat) String() string {
	return fmt.Sprintf("starttime=%v, duration=%v, bitrate=%v, streams=%v, score=%v, video=%v, audio=%v",
		v.Starttime, v.Duration, v.Bitrate, v.Streams, v.Score, v.HasVideo, v.HasAudio,
	)
}

// FFprobeVideo is the video object in ffprobe response.
type FFprobeVideo struct {
	// The codec type, should be video.
	CodecType string `json:"codec_type"`
	// The codec name, for example, h264, h265, vp6f, vp8, vp9, av1, or avs3.
	CodecName string `json:"codec_name"`
	// The codec profile, for example, High, Main, Baseline, or Constrained Baseline.
	Profile string `json:"profile"`
	// The width of video.
	Width int32 `json:"width"`
	// The height of video.
	Height int32 `json:"height"`
	// The pixel format, for example, yuv420p, yuv422p, yuv444p, yuv410p, yuv411p, yuvj420p,
	PixFormat string `json:"pix_fmt"`
	// The level of video.
	Level int32 `json:"level"`
	// The bitrate in bps.
	Bitrate string `json:"bit_rate"`
	// The start time in seconds.
	Starttime string `json:"start_time"`
	// The duration in seconds.
	Duration string `json:"duration"`
}

func (v *FFprobeVideo) String() string {
	return fmt.Sprintf("codec=%v, profile=%v, width=%v, height=%v, fmt=%v, level=%v, bitrate=%v",
		v.CodecName, v.Profile, v.Width, v.Height, v.PixFormat, v.Level, v.Bitrate,
	)
}

// FFprobeAudio is the audio object in ffprobe response.
type FFprobeAudio struct {
	// The codec type, should be audio.
	CodecType string `json:"codec_type"`
	// The codec name, for example, aac, mp3, opus, vorbis, or flac.
	CodecName string `json:"codec_name"`
	// The codec profile, for example, AAC LC, AAC HE, AAC HEv2, or AAC LD.
	Profile string `json:"profile"`
	// The sample format, for example, fltp, s16p, s32p, s64p, or dbl.
	SampleFormat string `json:"sample_fmt"`
	// The sample rate in Hz.
	SampleRate string `json:"sample_rate"`
	// The number of channels.
	Channels int32 `json:"channels"`
	// The channel layout, for example, mono, stereo, 5.1, or 7.1.
	ChannelLayout string `json:"channel_layout"`
	// The bitrate in bps.
	Bitrate string `json:"bit_rate"`
	// The start time in seconds.
	Starttime string `json:"start_time"`
	// The duration in seconds.
	Duration string `json:"duration"`
}

func (v *FFprobeAudio) String() string {
	return fmt.Sprintf("codec=%v, profile=%v, fmt=%v, rate=%v, channels=%v, layout=%v, bitrate=%v",
		v.CodecName, v.Profile, v.SampleFormat, v.SampleRate, v.Channels, v.ChannelLayout, v.Bitrate,
	)
}

// FFprobeSource is the source of virtual live, can be file or stream object.
type FFprobeSource struct {
	// The file name.
	Name string `json:"name"`
	// The file path.
	Path string `json:"path"`
	// The size in bytes.
	Size uint64 `json:"size"`
	// The file UUID.
	UUID string `json:"uuid"`
	// The target file name.
	Target string `json:"target"`
	// The source type.
	Type FFprobeSourceType `json:"type"`
	// The file format by ffprobe.
	Format *FFprobeFormat `json:"format"`
	// The video information by ffprobe.
	Video *FFprobeVideo `json:"video"`
	// The audio information by ffprobe.
	Audio *FFprobeAudio `json:"audio"`
}

func (v *FFprobeSource) String() string {
	return fmt.Sprintf("name=%v, path=%v, size=%v, uuid=%v, target=%v, type=%v, format=(%v), video=(%v), audio=(%v)",
		v.Name, v.Path, v.Size, v.UUID, v.Target, v.Type, v.Format, v.Video, v.Audio,
	)
}

// The FFmpegHeartbeat is used to manage the heartbeat of FFmpeg, the status of FFmpeg, by detecting the
// log message from FFmpeg output.
type FFmpegHeartbeat struct {
	// The starttime.
	starttime time.Time
	// The last update time.
	update time.Time

	// The first ready time.
	firstReadyTime time.Time
	// The last ready context.
	firstReadyCtx context.Context

	// Whether exit normally, the log is like:
	//		Exiting normally, received signal 2.
	exitingNormally bool
	// Successful parsed log count.
	parsedCount uint64
	// FFmpeg's standard cycle logs every 1 second. Additional logs, such as FFmpeg error logs, are stored
	// separately as extra logs.
	extraLogs []string
	// Last line of FFmpeg log.
	line, timestamp, speed string
	// Total count of failed to parsed logs.
	failedParsedCount uint64
	// Last line of log which is not parsed successfully.
	lastFailedParsed string
	// Total count of not changing log.
	notChangedCount uint64
	// Last line of log which is not changing.
	lastNotChanged string
	// Total count of log parsing the speed.
	failedSpeedCount uint64
	// Last failed parsing the speed log.
	lastFailedSpeed string
	// The most recent continuous high speed, such as 1.5x.
	veryFastSpeedCount uint64
	// The most recent continuous low speed, such as 0.5x.
	verySlowSpeedCount uint64

	// FFmpeg frame logs.
	FrameLogs chan string
	// FFmpeg extra logs (non-progress lines: errors, reconnect, exit), forwarded to
	// real-time consumers without blocking the reader.
	ExtraLogs chan string
	// Whether FFmpeg is EOF polling.
	PollingCtx context.Context
	// To cancel the FFmpeg.
	cancelFFmpeg context.CancelFunc

	// Exit when published for a duration.
	MaxStreamDuration time.Duration
	// The abnormal slow speed, such as 0.5x.
	AbnormalFastSpeed float64
	// Restart FFmpeg if it does not update for this duration. Defaults to 10 seconds, some
	// callers (e.g. the forward fanout reading a program that may hold the last frame during a
	// source outage) use a longer duration.
	MaxNoUpdateTime time.Duration
	// DisableSpeedGuard turns off the speed-based restart. The forward fanout is a `-c copy` relay:
	// its speed is the source timeline versus the wall clock, so a 1.7x reading means the SOURCE
	// runs fast, and restarting cannot fix it (observed 2026-12-11: a healthy fanout was killed
	// every few seconds at speed=1.77x).
	DisableSpeedGuard bool
}

// NewFFmpegHeartbeat create a new FFmpeg heartbeat manager, with cancelFFmpeg to cancel the FFmpeg
// process. Please note that the cancelFFmpeg is crucial because when timeout we need to directly
// cancel the execute of FFmpeg, or it will be blocked and endless waiting.
func NewFFmpegHeartbeat(cancelFFmpeg context.CancelFunc, opts ...func(*FFmpegHeartbeat)) *FFmpegHeartbeat {
	v := &FFmpegHeartbeat{
		starttime:    time.Now(),
		update:       time.Now(),
		FrameLogs:    make(chan string, 1),
		ExtraLogs:    make(chan string, 1),
		cancelFFmpeg: cancelFFmpeg,
		// Set the default duration to 0, no timeout duration.
		MaxStreamDuration: time.Duration(0),
		// Set the default abnormal fast speed to the global const.
		AbnormalFastSpeed: FFmpegAbnormalFastSpeed,
		// Restart FFmpeg if it does not update for a while.
		MaxNoUpdateTime: 10 * time.Second,
	}
	for _, opt := range opts {
		opt(v)
	}
	return v
}

// Parse the input URL u and update the configuration from query string. Note that it only works for
// URL based input, not for file.
func (v *FFmpegHeartbeat) Parse(u *url.URL) {
	q := u.Query()
	if qv := q.Get("max-stream-duration"); qv != "" {
		v.MaxStreamDuration, _ = time.ParseDuration(qv)
	}
	if qv := q.Get("abnormal-fast-speed"); qv != "" {
		v.AbnormalFastSpeed, _ = strconv.ParseFloat(qv, 64)
	}
}

// emitExtraLog stores an extra (non-progress) FFmpeg log line and forwards it to real-time
// consumers without blocking the stderr reader.
func (v *FFmpegHeartbeat) emitExtraLog(line string) {
	v.extraLogs = append(v.extraLogs, line)
	select {
	case v.ExtraLogs <- line:
	default:
	}
}

// ffmpegNoUpdateExpired reports whether a positive inactivity limit has elapsed.
// Zero disables the watchdog for forwards that intentionally hold the last frame.
func ffmpegNoUpdateExpired(updated, now time.Time, limit time.Duration) bool {
	return limit > 0 && updated.Add(limit).Before(now)
}

// restartForAbnormalSpeed decides whether the speed guard should restart FFmpeg. A duration
// timeout always applies; the speed counters apply only when the guard is enabled. The forward
// fanout disables it because `-c copy` speed is the source timeline versus the wall clock
// (measured 2026-12-11: speed 1.69–3.0 sustained while the source ran fast, and restarting the
// relay only dropped the downstream).
func (v *FFmpegHeartbeat) restartForAbnormalSpeed(max uint64, exitForTimeout bool) bool {
	if exitForTimeout {
		return true
	}
	if v.DisableSpeedGuard {
		return false
	}
	return v.veryFastSpeedCount > max || v.verySlowSpeedCount > max
}

// Polling the FFmpeg stderr and detect the error.
func (v *FFmpegHeartbeat) Polling(ctx context.Context, stderr io.Reader) {
	pollingReadyCtx, cancelPollingReady := context.WithCancel(ctx)
	logger.Tf(ctx, "FFmpeg: Start to polling heartbeat, start=%v, msd=%v, afs=%v",
		v.starttime, v.MaxStreamDuration, v.AbnormalFastSpeed)

	// Print the extra logs when quit.
	go func() {
		<-pollingReadyCtx.Done()

		select {
		case <-ctx.Done():
		case <-v.PollingCtx.Done():
		}
		logger.Tf(ctx, "FFmpeg: Quit exit-normally=%v, parsed=%v, failed=%v,<%v>, speed=%v,%v,%v,<%v>, not-change=%v,<%v>, extra logs is %v",
			v.exitingNormally, v.parsedCount, v.failedParsedCount, v.lastFailedParsed, v.failedSpeedCount,
			v.veryFastSpeedCount, v.verySlowSpeedCount, v.lastFailedSpeed, v.notChangedCount, v.lastNotChanged,
			strings.Join(v.extraLogs, " "))
	}()

	// Monitor FFmpeg update, restart if not update for a while.
	go func() {
		<-pollingReadyCtx.Done()

		for {
			select {
			case <-ctx.Done():
				return
			case <-v.PollingCtx.Done():
				return
			case <-time.After(3 * time.Second):
			}

			if ffmpegNoUpdateExpired(v.update, time.Now(), v.MaxNoUpdateTime) {
				logger.Wf(ctx, "FFmpeg: not update for %v, restart it", time.Since(v.update))
				v.cancelFFmpeg()
				return
			}
		}
	}()

	// Handle the FFmpeg log, detect the error and update the heartbeat.
	var firstNormalFrame bool
	var firstReadyCancel context.CancelFunc
	v.firstReadyCtx, firstReadyCancel = context.WithCancel(context.Background())
	handleOutputOfFFmpeg := func(ffmpegLog string) {
		// Filter the line of log.
		line := strings.TrimSpace(ffmpegLog)
		for strings.Contains(line, "= ") {
			line = strings.ReplaceAll(line, "= ", "=")
		}
		line = strings.ReplaceAll(line, "\n", " ")
		line = strings.ReplaceAll(line, "\r", " ")

		// Whether exit normally.
		if strings.Contains(line, "Exiting normally") {
			v.exitingNormally = true
		}

		// Handle the extra logs.
		if !strings.Contains(line, "size=") && !strings.Contains(line, "time=") {
			v.emitExtraLog(line)
			return
		}
		if strings.Contains(line, "time=N/A") || strings.Contains(line, "speed=N/A") {
			v.emitExtraLog(line)
			return
		}

		// Scanf the log line, get the time and speed.
		timestamp, speed, err := ParseFFmpegCycleLog(line)
		if err != nil {
			v.failedParsedCount, v.lastFailedParsed = v.failedParsedCount+1, line
			return
		}

		// The FFmpeg is alive, only if time is changing.
		if v.timestamp == timestamp {
			v.notChangedCount, v.lastNotChanged = v.notChangedCount+1, line
			return
		}

		// During live streaming, the speed should typically be approximately 1x. At times, particularly
		// during initialization, it might exceed 1x, but the mean rate should remain at 1x.
		if speedv, err := strconv.ParseFloat(strings.Trim(speed, "x"), 64); err != nil || speedv <= 0 {
			v.failedSpeedCount, v.lastFailedSpeed = v.failedSpeedCount+1, line
		} else {
			// The number of consecutive instances of high speed, like 1.5x.
			if speedv > v.AbnormalFastSpeed {
				v.veryFastSpeedCount++
			} else {
				v.veryFastSpeedCount = 0
			}

			// The number of continuous instances of low speed, like 0.5x.
			if speedv < FFmpegAbnormalSlowSpeed {
				v.verySlowSpeedCount++
			} else {
				v.verySlowSpeedCount = 0
			}

			// Whether exit for timeout.
			var exitForTimeout bool
			if v.MaxStreamDuration > 0 && time.Now().After(v.starttime.Add(v.MaxStreamDuration)) {
				logger.Tf(ctx, "FFmpeg: exit after duration=%v, start=%v, now=%v",
					v.MaxStreamDuration, v.starttime, time.Now())
				exitForTimeout = true
			}

			// If the speed is very fast or slow, restart FFmpeg. The fanout disables this: its speed
			// reflects the source timeline, not a fault in the relay.
			if mv := RestartFFmpegCountAbnormalSpeed; v.restartForAbnormalSpeed(mv, exitForTimeout) {
				logger.Wf(ctx, "FFmpeg: abnormal speed=%v, fast=%v, slow=%v, mv=%v, timeout=%v,%v, restart it",
					speed, v.veryFastSpeedCount, v.verySlowSpeedCount, mv, exitForTimeout, v.MaxStreamDuration)
				v.cancelFFmpeg()
				return
			}
		}

		v.update, v.parsedCount = time.Now(), v.parsedCount+1
		v.line, v.timestamp, v.speed = line, timestamp, speed
		if !firstNormalFrame {
			firstNormalFrame, v.firstReadyTime = true, time.Now()
			firstReadyCancel()

			logger.Tf(ctx, "FFmpeg: First normal frame, parsed=%v, failed=%v,<%v>, speed=%v,%v,%v,<%v>, not-change=%v,<%v>, last=<%v>",
				v.parsedCount, v.failedParsedCount, v.lastFailedParsed, v.failedSpeedCount,
				v.veryFastSpeedCount, v.verySlowSpeedCount, v.lastFailedSpeed, v.notChangedCount, v.lastNotChanged,
				v.line)
		}

		// Handle the routine heartbeat logs.
		select {
		case <-ctx.Done():
		case v.FrameLogs <- line:
		}
	}

	// Read stderr to update status and output of FFmpeg.
	go func() {
		defer v.cancelFFmpeg()

		var pollingCancel context.CancelFunc
		v.PollingCtx, pollingCancel = context.WithCancel(ctx)
		defer pollingCancel()

		// Let other goroutines to run, which depends on v.PollingCtx.
		cancelPollingReady()

		buf := make([]byte, 4096)
		for ctx.Err() == nil {
			nn, err := stderr.Read(buf)
			if nn > 0 {
				handleOutputOfFFmpeg(string(buf[:nn]))
			}

			if err != nil && !v.exitingNormally {
				logger.Wf(ctx, "FFmpeg: read stderr failed: %v", err)
			}
			if nn == 0 && !v.exitingNormally {
				logger.Wf(ctx, "FFmpeg: EOF of stderr")
			}

			if err != nil || nn == 0 {
				return
			}
		}
	}()

	// Print the log every 30s.
	go func() {
		<-pollingReadyCtx.Done()

		for {
			select {
			case <-ctx.Done():
				return
			case <-v.PollingCtx.Done():
				return
			case <-time.After(15 * time.Second):
				logger.Tf(ctx, "FFmpeg: Running parsed=%v, failed=%v,<%v>, speed=%v,%v,%v,<%v>, not-change=%v,<%v>, last=<%v>",
					v.parsedCount, v.failedParsedCount, v.lastFailedParsed, v.failedSpeedCount,
					v.veryFastSpeedCount, v.verySlowSpeedCount, v.lastFailedSpeed, v.notChangedCount, v.lastNotChanged,
					v.line)
			}
		}
	}()

	// Must wait for v.PollingCtx to be ready, because user depends on it.
	<-pollingReadyCtx.Done()
}

// If the speed of FFmpeg exceed this value, it's abnormal.
const FFmpegAbnormalFastSpeed = 1.5

// If the speed of FFmpeg lower than this value, it's abnormal.
const FFmpegAbnormalSlowSpeed = 0.5

// If the speed of FFmpeg exceed this value for a long time, restart FFmpeg.
const RestartFFmpegCountAbnormalSpeed = uint64(30)

// ParseFFmpegCycleLog parse the FFmpeg cycle log, return the timestamp and speed. The log is mostly like:
//
//	size=18859kB time=00:10:09.38 bitrate=253.5kbits/s speed=1x
//	frame=184 fps=9.7 q=28.0 size=364kB time=00:00:19.41 bitrate=153.7kbits/s dup=0 drop=235 speed=1.03x
func ParseFFmpegCycleLog(line string) (timestamp, speed string, err error) {
	re := regexp.MustCompile(`time=(\S+)( .*)speed=(\S+)`)
	matches := re.FindStringSubmatch(line)
	if len(matches) != 4 {
		err = errors.Errorf("parse %v failed, matches=%v", line, matches)
		return
	}
	timestamp, speed = matches[1], matches[3]
	return
}

// MediaFormat is the format object in ffprobe response.
type MediaFormat struct {
	Starttime string  `json:"start_time"`
	Duration  float64 `json:"duration"`
	Bitrate   int64   `json:"bit_rate"`
	Streams   int32   `json:"nb_streams"`
	Score     int32   `json:"probe_score"`
	HasVideo  bool    `json:"has_video"`
	HasAudio  bool    `json:"has_audio"`
}

func (v *MediaFormat) FromFFprobeFormat(format *FFprobeFormat) error {
	v.Starttime = format.Starttime
	v.Streams = format.Streams
	v.Score = format.Score
	v.HasVideo = format.HasVideo
	v.HasAudio = format.HasAudio

	if fv, err := strconv.ParseFloat(format.Duration, 64); err != nil {
		return errors.Wrapf(err, "parse duration %v of %v", format.Duration, format)
	} else {
		v.Duration = fv
	}

	if iv, err := strconv.ParseInt(format.Bitrate, 10, 64); err != nil {
		return errors.Wrapf(err, "parse bitrate %v of %v", format.Bitrate, format)
	} else {
		v.Bitrate = iv
	}

	return nil
}

func (v *MediaFormat) String() string {
	return fmt.Sprintf("starttime=%v, duration=%v, bitrate=%v, streams=%v, score=%v, video=%v, audio=%v",
		v.Starttime, v.Duration, v.Bitrate, v.Streams, v.Score, v.HasVideo, v.HasAudio,
	)
}

// FFprobeFileFormat use ffprobe to probe the file, return the format of file.
// StreamFPS is the frame-rate statistics sampled from a live stream, used to detect an
// abnormal source whose frame rate jumps around (e.g. a variable frame rate source).
type StreamFPS struct {
	FPS      float64 `json:"fps"`
	JitterMS float64 `json:"jitter_ms"`
	Abnormal bool    `json:"abnormal"`
}

// Reasons a frame-rate sample can fail. They are reported to the caller instead of being
// collapsed into a generic 500, so the UI can say what actually went wrong.
const (
	// FpsProbeReasonTimeout: ffprobe could not finish the sample window in time.
	FpsProbeReasonTimeout = "timeout"
	// FpsProbeReasonNoFrames: the stream produced no usable frame timestamps.
	FpsProbeReasonNoFrames = "no-frames"
	// FpsProbeReasonFailed: any other probe failure (stream gone, unsupported input, ...).
	FpsProbeReasonFailed = "failed"
)

// FpsProbeError carries why a sample failed, so the failure survives the cache and the
// HTTP layer instead of degrading into an opaque error string.
type FpsProbeError struct {
	Reason string
	Err    error
}

func (v *FpsProbeError) Error() string { return v.Err.Error() }
func (v *FpsProbeError) Unwrap() error { return v.Err }

// abnormalFPSJitterCV is the coefficient of variation of the frame intervals above which
// a stream is considered abnormal. A clean CFR source has near-zero variation (only the
// millisecond rounding of ffprobe), while a VFR source has a large one.
const abnormalFPSJitterCV = 0.15

// abnormalFPSJitterMS avoids marking normal encoder/network timestamp noise as abnormal.
const abnormalFPSJitterMS = 5.0

func computeStreamFPS(deltas []float64) (*StreamFPS, error) {
	if len(deltas) < 2 {
		return nil, errors.New("no enough frames")
	}

	var mean, variance float64
	for _, delta := range deltas {
		mean += delta
	}
	mean /= float64(len(deltas))
	for _, delta := range deltas {
		variance += (delta - mean) * (delta - mean)
	}
	stddev := math.Sqrt(variance / float64(len(deltas)))
	jitterMS := math.Round(stddev*1000*10) / 10

	return &StreamFPS{
		FPS:      math.Round(1/mean*10) / 10,
		JitterMS: jitterMS,
		Abnormal: mean > 0 && stddev/mean > abnormalFPSJitterCV && jitterMS > abnormalFPSJitterMS,
	}, nil
}

// fpsProbeSampleSeconds is the length of the live sample window. Sampling a fixed
// wall-clock window instead of a fixed frame count keeps the probe latency bounded for
// any frame rate: a 150-frame sample needs 6s on a 25fps stream, which overran the old
// 5s probe timeout, so every stream below 30fps failed with a 500. A time window also
// yields more frames (and thus a better jitter estimate) for high-fps streams.
const fpsProbeSampleSeconds = 3

// fpsProbeTimeout bounds the whole probe: the sample window plus the time to open the
// RTMP player and decode the frames. A stalled stream (no frames arriving) is killed
// here instead of hanging the API request forever.
const fpsProbeTimeout = 7 * time.Second

// fpsProbeReadTimeout bounds a single blocking read inside ffprobe. A publisher that stays
// connected but sends nothing would otherwise block forever, forcing us to SIGKILL the process
// and lose the reason for the failure.
const fpsProbeReadTimeout = 4 * time.Second

// fpsProbeFailureReason turns ffprobe's own message into a stable reason code. Classifying from
// the process output (rather than the context state) is deterministic: it does not depend on
// whether the timeout goroutine set Err() before or after the process died.
func fpsProbeFailureReason(detail string, runErr error, probeCtx context.Context) string {
	msg := strings.ToLower(detail)
	switch {
	case strings.Contains(msg, "timed out"), strings.Contains(msg, "timeout"):
		return FpsProbeReasonTimeout
	case strings.Contains(msg, "end of file"), strings.Contains(msg, "server error"):
		return FpsProbeReasonFailed
	}
	// A SIGKILL here can only come from our own deadline: ffprobe reports its own failures with
	// an exit status. This is deterministic and does not depend on clock comparison.
	if runErr != nil && strings.Contains(strings.ToLower(runErr.Error()), "signal: killed") {
		return FpsProbeReasonTimeout
	}
	if deadline, ok := probeCtx.Deadline(); ok && !time.Now().Before(deadline) {
		return FpsProbeReasonTimeout
	}
	return FpsProbeReasonFailed
}

// firstNonEmptyLine returns the first non-blank line, keeping ffprobe's error readable in one
// log line and in the API payload.
func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// ProbeStreamFPS samples the frames of a live stream via ffprobe and computes the
// frame-rate statistics. The abnormal flag is set when the frame intervals vary too much
// (coefficient of variation > abnormalFPSJitterCV and jitter > abnormalFPSJitterMS),
// which makes the fps jump around and may cause playback stutter.
func ProbeStreamFPS(ctx context.Context, app, stream string) (*StreamFPS, error) {
	// Sample the local stream, e.g. rtmp://127.0.0.1:1935/live/livestream. Read the
	// first fpsProbeSampleSeconds of media (%+N) so the probe duration is independent
	// of the frame rate.
	url := fmt.Sprintf("rtmp://127.0.0.1:1935/%v/%v", app, stream)
	args := []string{
		"-v", "error", "-select_streams", "v:0",
		"-show_entries", "frame=pts_time", "-of", "csv=p=0",
		// Let ffprobe itself give up on a silent connection instead of being SIGKILLed: a killed
		// process loses its error message, which is why every failure used to look identical.
		"-rw_timeout", fmt.Sprintf("%d", int(fpsProbeReadTimeout/time.Microsecond)),
		"-read_intervals", fmt.Sprintf("%%+%d", fpsProbeSampleSeconds),
		url,
	}

	// The sample is shared by whoever asked for it (singleflight) and is expensive, so it must
	// not be tied to one client's request lifetime: a closed console tab used to kill ffprobe
	// and surface as "signal: killed". Detach it and bound it with its own timeout only.
	probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fpsProbeTimeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, "ffprobe", args...)
	var probeErr bytes.Buffer
	cmd.Stderr = &probeErr

	startedAt := time.Now()
	stdout, err := cmd.Output()
	if err != nil {
		elapsed := time.Since(startedAt).Round(time.Millisecond)
		detail := firstNonEmptyLine(probeErr.String())
		reason := fpsProbeFailureReason(detail, err, probeCtx)
		// The elapsed time and context state make a killed probe diagnosable: a timeout must
		// reach the deadline, anything faster was stopped for another reason.
		msg := fmt.Sprintf("probe %v: %v after %v (ctx=%v)", url, err, elapsed, probeCtx.Err())
		if detail != "" {
			msg = fmt.Sprintf("%v (%v)", msg, detail)
		}
		return nil, &FpsProbeError{Reason: reason, Err: errors.New(msg)}
	}

	// Compute the deltas of consecutive frame timestamps, skip the sync jump of the
	// first frame (RTMP may start with a negative offset).
	var prev float64
	var deltas []float64
	for _, line := range strings.Split(strings.TrimSpace(string(stdout)), "\n") {
		pts, err := strconv.ParseFloat(strings.TrimSpace(line), 64)
		if err != nil {
			continue
		}
		if prev > 0 {
			if delta := pts - prev; delta > 0 {
				deltas = append(deltas, delta)
			}
		}
		prev = pts
	}

	fps, err := computeStreamFPS(deltas)
	if err != nil {
		return nil, &FpsProbeError{Reason: FpsProbeReasonNoFrames, Err: errors.Wrapf(err, "for %v", url)}
	}
	return fps, nil
}

func FFprobeFileFormat(ctx context.Context, filename string) (format *MediaFormat, video *FFprobeVideo, audio *FFprobeAudio, err error) {
	args := []string{
		"-show_error", "-show_private_data", "-v", "quiet", "-find_stream_info", "-print_format", "json",
		"-show_format", "-show_streams",
	}
	args = append(args, "-i", filename)

	var stdout []byte
	stdout, err = exec.CommandContext(ctx, "ffprobe", args...).Output()
	if err != nil {
		err = errors.Wrapf(err, "probe %v", filename)
		return
	}

	// Parse the format.
	ffprobeFormat := struct {
		Format FFprobeFormat `json:"format"`
	}{}
	if err = json.Unmarshal([]byte(stdout), &ffprobeFormat); err != nil {
		err = errors.Wrapf(err, "parse format %v", stdout)
		return
	}

	// Parse video streams.
	videos := struct {
		Streams []FFprobeVideo `json:"streams"`
	}{}
	if err = json.Unmarshal([]byte(stdout), &videos); err != nil {
		err = errors.Wrapf(err, "parse video streams %v", stdout)
		return
	}
	var matchVideo *FFprobeVideo
	for _, video := range videos.Streams {
		if video.CodecType == "video" {
			matchVideo = &video
			ffprobeFormat.Format.HasVideo = true
			break
		}
	}

	// Parse audio streams.
	audios := struct {
		Streams []FFprobeAudio `json:"streams"`
	}{}
	if err = json.Unmarshal([]byte(stdout), &audios); err != nil {
		err = errors.Wrapf(err, "parse audio streams %v", stdout)
		return
	}
	var matchAudio *FFprobeAudio
	for _, audio := range audios.Streams {
		if audio.CodecType == "audio" {
			matchAudio = &audio
			ffprobeFormat.Format.HasAudio = true
			break
		}
	}

	// Parse to the format.
	format = &MediaFormat{}
	if err = format.FromFFprobeFormat(&ffprobeFormat.Format); err != nil {
		err = errors.Wrapf(err, "from ffprobe format %v", ffprobeFormat.Format)
		return
	}

	video = matchVideo
	audio = matchAudio
	return
}
