package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/segmentio/kafka-go"
)

const BehaviorConsumerGroup = "strata.heat.v1"

type queueDepth struct{ Ready, Unacked, Consumers int64 }
type lagSample struct{ Lag, Missing, Partitions int64 }
type BrokerMonitorConfig struct {
	RabbitManagementURL, RabbitURL, KafkaTopic, KafkaGroup string
	KafkaBrokers                                           []string
	Interval                                               time.Duration
}
type kafkaMonitorClient interface {
	Metadata(context.Context, *kafka.MetadataRequest) (*kafka.MetadataResponse, error)
	ListOffsets(context.Context, *kafka.ListOffsetsRequest) (*kafka.ListOffsetsResponse, error)
	OffsetFetch(context.Context, *kafka.OffsetFetchRequest) (*kafka.OffsetFetchResponse, error)
}
type BrokerMonitor struct {
	metrics                   *Metrics
	config                    BrokerMonitorConfig
	client                    *http.Client
	kafka                     kafkaMonitorClient
	closeKafka                func()
	username, password, vhost string
}

func NewBrokerMonitor(config BrokerMonitorConfig, metrics *Metrics) (*BrokerMonitor, error) {
	if metrics == nil {
		return nil, errors.New("broker monitor requires metrics")
	}
	management, err := url.Parse(config.RabbitManagementURL)
	if err != nil || management.Host == "" || (management.Scheme != "http" && management.Scheme != "https") || management.User != nil || management.RawQuery != "" || management.Fragment != "" || (management.Path != "" && management.Path != "/") {
		return nil, errors.New("invalid RABBIT_MANAGEMENT_URL")
	}
	// Match the installed AMQP driver's defaults (guest/guest and root vhost),
	// including URLs with no userinfo or only a username.
	rabbit, err := amqp.ParseURI(config.RabbitURL)
	if err != nil {
		return nil, errors.New("invalid Rabbit monitor credentials")
	}
	if len(config.KafkaBrokers) == 0 || strings.TrimSpace(config.KafkaTopic) == "" {
		return nil, errors.New("broker monitor requires Kafka broker and topic")
	}
	if config.KafkaGroup == "" {
		config.KafkaGroup = BehaviorConsumerGroup
	}
	if config.Interval == 0 {
		config.Interval = 15 * time.Second
	}
	if config.Interval < 5*time.Second || config.Interval > 5*time.Minute {
		return nil, errors.New("broker monitor interval must be 5s..5m")
	}
	config.RabbitManagementURL = strings.TrimRight(config.RabbitManagementURL, "/")
	transport := &kafka.Transport{DialTimeout: 2 * time.Second, IdleTimeout: 10 * time.Second}
	monitor := &BrokerMonitor{metrics: metrics, config: config, username: rabbit.Username, password: rabbit.Password, vhost: rabbit.Vhost,
		client: &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{MaxIdleConns: 2, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		kafka:  &kafka.Client{Addr: kafka.TCP(config.KafkaBrokers...), Timeout: 4 * time.Second, Transport: transport}, closeKafka: transport.CloseIdleConnections}
	metrics.diagnostics.mu.Lock()
	metrics.diagnostics.rabbit.enabled = true
	metrics.diagnostics.kafka.enabled = true
	metrics.diagnostics.mu.Unlock()
	return monitor, nil
}

// Run samples independently per broker. Scrapes/status requests never initiate
// this I/O, and one unavailable broker cannot hold the other's refresh hostage.
func (m *BrokerMonitor) Run(ctx context.Context) {
	defer m.client.CloseIdleConnections()
	defer m.closeKafka()
	var workers sync.WaitGroup
	for _, broker := range []string{"rabbitmq", "kafka"} {
		workers.Add(1)
		go func(name string) {
			defer workers.Done()
			ticker := time.NewTicker(m.config.Interval)
			defer ticker.Stop()
			for {
				m.sample(ctx, name)
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}(broker)
	}
	workers.Wait()
}

func (m *BrokerMonitor) sample(parent context.Context, broker string) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var queues [3]queueDepth
	var lag lagSample
	var err error
	if broker == "rabbitmq" {
		queues, err = m.rabbitDepth(ctx)
	} else {
		lag, err = readKafkaLag(ctx, m.kafka, m.config.KafkaTopic, m.config.KafkaGroup)
	}
	now := time.Now().Unix()
	d := &m.metrics.diagnostics
	d.mu.Lock()
	sample := &d.rabbit
	if broker == "kafka" {
		sample = &d.kafka
	}
	sample.checked = now
	sample.ok = err == nil
	if err == nil {
		sample.success = now
		if broker == "rabbitmq" {
			d.rabbitQueues = queues
		} else {
			d.kafkaLag = lag.Lag
			d.kafkaMissing = lag.Missing
			d.kafkaPartitions = lag.Partitions
		}
	} else {
		sample.errors++
	}
	d.mu.Unlock()
	if err != nil && parent.Err() == nil {
		slog.Warn("broker metric sampling failed", "broker", broker, "error", err)
	}
}

func (m *BrokerMonitor) rabbitDepth(ctx context.Context) ([3]queueDepth, error) {
	var result [3]queueDepth
	for index, queue := range []string{"strata.tasks.v1", "strata.tasks.retry.v1", "strata.tasks.dead.v1"} {
		endpoint := m.config.RabbitManagementURL + "/api/queues/" + url.PathEscape(m.vhost) + "/" + url.PathEscape(queue)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return result, errors.New("invalid Rabbit management request")
		}
		req.SetBasicAuth(m.username, m.password)
		response, err := m.client.Do(req)
		if err != nil {
			return result, errors.New("Rabbit management request failed")
		}
		var payload struct {
			Consumers *int64 `json:"consumers"`
			Ready     *int64 `json:"messages_ready"`
			Unacked   *int64 `json:"messages_unacknowledged"`
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			return result, fmt.Errorf("Rabbit management returned HTTP %d", response.StatusCode)
		}
		err = json.NewDecoder(io.LimitReader(response.Body, 512<<10)).Decode(&payload)
		response.Body.Close()
		if err != nil || payload.Consumers == nil || *payload.Consumers < 0 || payload.Ready == nil || payload.Unacked == nil || *payload.Ready < 0 || *payload.Unacked < 0 {
			return result, errors.New("Rabbit management omitted a valid queue depth")
		}
		result[index] = queueDepth{*payload.Ready, *payload.Unacked, *payload.Consumers}
	}
	return result, nil
}

// Lag is the retained offset distance after the group's committed *next* offset. For a
// partition with no commit, this application's FirstOffset policy starts at the
// earliest retained offset; missing commits are exposed separately, not as -1.
func readKafkaLag(ctx context.Context, client kafkaMonitorClient, topic, group string) (lagSample, error) {
	var result lagSample
	metadata, err := client.Metadata(ctx, &kafka.MetadataRequest{Topics: []string{topic}})
	if err != nil || metadata == nil {
		return result, errors.New("Kafka metadata request failed")
	}
	var partitions []int
	seen := map[int]bool{}
	for _, entry := range metadata.Topics {
		if entry.Name != topic {
			continue
		}
		if entry.Error != nil {
			return result, errors.New("Kafka topic metadata unavailable")
		}
		for _, partition := range entry.Partitions {
			if partition.Error != nil || partition.ID < 0 || seen[partition.ID] {
				return result, errors.New("Kafka partition metadata invalid")
			}
			seen[partition.ID] = true
			partitions = append(partitions, partition.ID)
		}
	}
	if len(partitions) == 0 || len(partitions) > 256 {
		return result, errors.New("Kafka monitor requires 1..256 topic partitions")
	}
	requests := make([]kafka.OffsetRequest, 0, len(partitions)*2)
	for _, partition := range partitions {
		requests = append(requests, kafka.FirstOffsetOf(partition), kafka.LastOffsetOf(partition))
	}
	// Read commits before log end offsets. A consumer advancing while we sample
	// must not appear ahead of an earlier end-offset observation.
	committed, err := client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{GroupID: group, Topics: map[string][]int{topic: partitions}})
	if err != nil || committed == nil || committed.Error != nil {
		return result, errors.New("Kafka committed offset request failed")
	}
	offsets, err := client.ListOffsets(ctx, &kafka.ListOffsetsRequest{Topics: map[string][]kafka.OffsetRequest{topic: requests}})
	if err != nil || offsets == nil {
		return result, errors.New("Kafka log offset request failed")
	}
	bounds := map[int]kafka.PartitionOffsets{}
	for _, entry := range offsets.Topics[topic] {
		if entry.Error != nil || entry.FirstOffset < 0 || entry.LastOffset < entry.FirstOffset {
			return result, errors.New("Kafka retained offset range invalid")
		}
		if _, ok := bounds[entry.Partition]; ok {
			return result, errors.New("Kafka repeated offset range")
		}
		bounds[entry.Partition] = entry
	}
	commits := map[int]int64{}
	for _, entry := range committed.Topics[topic] {
		if entry.Error != nil {
			return result, errors.New("Kafka partition commit unavailable")
		}
		if _, ok := commits[entry.Partition]; ok {
			return result, errors.New("Kafka repeated committed offset")
		}
		commits[entry.Partition] = entry.CommittedOffset
	}
	for _, partition := range partitions {
		span, ok := bounds[partition]
		if !ok {
			return result, errors.New("Kafka missing retained offset range")
		}
		next, ok := commits[partition]
		if !ok {
			return result, errors.New("Kafka omitted requested partition commit")
		}
		if next == -1 {
			next = span.FirstOffset
			result.Missing++
		}
		if next < span.FirstOffset || next > span.LastOffset {
			return result, errors.New("Kafka committed offset is outside retained range")
		}
		result.Lag += span.LastOffset - next
	}
	result.Partitions = int64(len(partitions))
	return result, nil
}
