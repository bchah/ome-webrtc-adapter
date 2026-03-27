#!/bin/bash
go mod download
go build -o bin/adapter ./cmd/adapter