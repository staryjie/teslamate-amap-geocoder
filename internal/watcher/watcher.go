package watcher

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/staryjie/teslamate-amap-geocoder/internal/config"
	"github.com/staryjie/teslamate-amap-geocoder/internal/logging"
)

// Event 是车辆状态变化事件。
type Event struct {
	CarID int64
	State string
	At    time.Time
}

// Watcher 订阅 TeslaMate 的车辆状态主题，只负责把事件丢进 channel。
type Watcher struct {
	cfg    *config.Config
	log    *slog.Logger
	events chan Event
	client mqtt.Client
	// subscribed 只在订阅回调成功后才置 1；Connected 同时要求
	// 连接存在且订阅成功，避免“连上了但没订阅”被当成正常。
	subscribed atomic.Bool
}

// New 创建 watcher。
func New(cfg *config.Config, log *slog.Logger) *Watcher {
	return &Watcher{
		cfg:    cfg,
		log:    log,
		events: make(chan Event, 64),
	}
}

// Events 返回事件 channel。
func (w *Watcher) Events() <-chan Event { return w.events }

// Start 连接 MQTT 并订阅主题。
func (w *Watcher) Start(ctx context.Context) error {
	opts := mqtt.NewClientOptions().
		AddBroker(w.cfg.MQTTURL).
		SetClientID(w.cfg.MQTTClientID).
		SetUsername(w.cfg.MQTTUsername).
		SetPassword(w.cfg.MQTTPassword).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetKeepAlive(30 * time.Second).
		SetCleanSession(true)

	opts.SetOnConnectHandler(func(c mqtt.Client) {
		w.subscribed.Store(false)
		tok := c.Subscribe(w.cfg.MQTTTopic, 0, w.handle)
		if !tok.WaitTimeout(10 * time.Second) {
			w.log.Warn("订阅 MQTT 超时", "topic", w.cfg.MQTTTopic)
			return
		}
		if err := tok.Error(); err != nil {
			w.log.Warn("订阅 MQTT 失败", "topic", w.cfg.MQTTTopic, "error", logging.SafeError(err))
			return
		}
		w.subscribed.Store(true)
		w.log.Info("已订阅 MQTT", "topic", w.cfg.MQTTTopic)
	})
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) {
		w.log.Warn("MQTT 连接断开，等待自动重连", "error", logging.SafeError(err))
	})

	w.client = mqtt.NewClient(opts)
	tok := w.client.Connect()
	if !tok.WaitTimeout(15 * time.Second) {
		w.client.Disconnect(0)
		return fmt.Errorf("连接 MQTT 超时: %s", w.cfg.MQTTURL)
	}
	if err := tok.Error(); err != nil {
		w.client.Disconnect(0)
		return fmt.Errorf("连接 MQTT 失败: %w", err)
	}
	return nil
}

// Close 断开 MQTT。
func (w *Watcher) Close() {
	if w.client != nil && w.client.IsConnected() {
		w.client.Disconnect(250)
	}
}

// Connected 报告 MQTT 是否已连接且订阅成功，供健康检查使用。
func (w *Watcher) Connected() bool {
	if w == nil || w.client == nil {
		return false
	}
	return w.client.IsConnected() && w.subscribed.Load()
}

func (w *Watcher) handle(_ mqtt.Client, msg mqtt.Message) {
	// retained 消息是订阅时的旧快照，启动扫描已经覆盖，不重复触发。
	if msg.Retained() {
		return
	}
	topic := msg.Topic()
	carID, ok := parseCarID(topic)
	if !ok {
		return
	}
	state := parseState(msg.Payload())
	if state == "" {
		return
	}
	ev := Event{CarID: carID, State: state, At: time.Now()}
	select {
	case w.events <- ev:
	default:
		w.log.Warn("事件队列已满，丢弃事件，等待对账兜底", "car_id", carID, "state", state)
	}
}

func parseCarID(topic string) (int64, bool) {
	parts := strings.Split(strings.Trim(topic, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "cars" {
			id, err := strconv.ParseInt(parts[i+1], 10, 64)
			if err != nil {
				return 0, false
			}
			return id, true
		}
	}
	return 0, false
}

func parseState(payload []byte) string {
	text := strings.TrimSpace(string(payload))
	if text == "" {
		return ""
	}
	if strings.HasPrefix(text, "{") {
		var m map[string]any
		if err := json.Unmarshal(payload, &m); err != nil {
			return ""
		}
		if v, ok := m["state"].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	return text
}
