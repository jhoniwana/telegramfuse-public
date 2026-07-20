#!/bin/bash

# TelegramFUSE Runner Script
# Handles cleanup, building, and running in one script

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

MOUNT_POINT="./telegramfs"

echo "========================================="
echo "  TelegramFUSE - Telegram File System"
echo "========================================="
echo ""

# Force cleanup
echo "Cleaning up..."
pkill -9 -f telegramfuse 2>/dev/null
fusermount -uz "$MOUNT_POINT" 2>/dev/null
umount -l "$MOUNT_POINT" 2>/dev/null
sleep 1

# Remove and recreate mount point
rm -rf "$MOUNT_POINT"
mkdir -p "$MOUNT_POINT"
chmod 755 "$MOUNT_POINT"

# Clean cache and DB
rm -rf .telegramfs_cache
rm -f telegramfs.db

# Check if binary exists, build if not
if [ ! -f "./telegramfuse" ]; then
    echo "Binary not found. Building..."
    go build -o telegramfuse . || {
        echo "Build failed!"
        exit 1
    }
fi

echo "Mount point ready: $MOUNT_POINT"
echo ""
echo "Starting TelegramFUSE in background..."
echo ""

# Run the application in background (non-interactive mode)
nohup ./telegramfuse </dev/null > /tmp/telegramfs.log 2>&1 &
PID=$!
echo "Started with PID: $PID"
echo ""

# Wait for mount to be ready
echo "Waiting for mount to be ready..."
for i in {1..20}; do
    sleep 1
    if mountpoint -q "$MOUNT_POINT" 2>/dev/null; then
        echo "Mount ready!"
        break
    fi
    if [ $i -eq 20 ]; then
        echo "Timeout waiting for mount. Check /tmp/telegramfs.log for errors"
        cat /tmp/telegramfs.log
        exit 1
    fi
done

echo ""
echo "=== FILES ==="
ls -la "$MOUNT_POINT/" 2>&1

echo ""
echo "=== LIVE LOGS ==="
echo "Press Ctrl+C to stop viewing logs (app continues running)"
echo "To stop the app: kill $PID && fusermount -u $MOUNT_POINT"
echo ""
tail -f /tmp/telegramfs.log
