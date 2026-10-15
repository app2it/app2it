package logger

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
)

const MaxBatchBytes = 2 << 20

type CloudEvent struct {
	ID        string `json:"id"`
	Timestamp int64  `json:"timestamp"`
	Message   string `json:"message"`
}
type CloudBatch struct {
	MessageType string       `json:"messageType"`
	Owner       string       `json:"owner"`
	LogGroup    string       `json:"logGroup"`
	LogStream   string       `json:"logStream"`
	Events      []CloudEvent `json:"logEvents"`
}

// DecodeCloudWatch bounds the envelope and decompressed JSON independently.
// Account/function authorization belongs to the receiving control plane.
func DecodeCloudWatch(payload []byte) (*CloudBatch, error) {
	if len(payload) > MaxBatchBytes {
		return nil, fmt.Errorf("CloudWatch envelope exceeds size limit")
	}
	var envelope struct {
		AWSLogs struct {
			Data string `json:"data"`
		} `json:"awslogs"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("decode CloudWatch envelope: %w", err)
	}
	compressed, err := base64.StdEncoding.DecodeString(envelope.AWSLogs.Data)
	if err != nil {
		return nil, fmt.Errorf("decode CloudWatch base64: %w", err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("decode CloudWatch gzip: %w", err)
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, MaxBatchBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read CloudWatch gzip: %w", err)
	}
	if len(data) > MaxBatchBytes {
		return nil, fmt.Errorf("CloudWatch batch exceeds size limit")
	}
	var batch CloudBatch
	if err := json.Unmarshal(data, &batch); err != nil {
		return nil, fmt.Errorf("decode CloudWatch batch: %w", err)
	}
	if batch.MessageType != "DATA_MESSAGE" && batch.MessageType != "CONTROL_MESSAGE" {
		return nil, fmt.Errorf("unknown CloudWatch message type")
	}
	return &batch, nil
}
