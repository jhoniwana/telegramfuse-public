#!/bin/bash

# TelegramFUSE + Jellyfin - Interactive Setup Script
# Guides user through the entire setup process

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

MOUNT_POINT="./telegramfs"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

echo -e "${BLUE}"
echo "╔══════════════════════════════════════════════════════════╗"
echo "║          TelegramFUSE + Jellyfin Setup Wizard           ║"
echo "║                                                         ║"
echo "║  Mounts your Telegram channel as a local filesystem     ║"
echo "║  and streams it to Jellyfin for media playback          ║"
echo "╚══════════════════════════════════════════════════════════╝"
echo -e "${NC}"

# Step 1: Check prerequisites
echo -e "${YELLOW}[Step 1/6] Checking prerequisites...${NC}"

# Check Go
if ! command -v go &> /dev/null; then
    echo -e "${RED}✗ Go is not installed. Install it first: https://go.dev/doc/install${NC}"
    exit 1
fi
echo -e "${GREEN}✓ Go $(go version | awk '{print $3}')${NC}"

# Check Docker
if ! command -v docker &> /dev/null; then
    echo -e "${RED}✗ Docker is not installed. Install it first: https://docs.docker.com/get-docker/${NC}"
    exit 1
fi
echo -e "${GREEN}✓ Docker $(docker --version | awk '{print $3}')${NC}"

# Check FUSE
if ! command -v fusermount &> /dev/null && ! command -v fusermount3 &> /dev/null; then
    echo -e "${RED}✗ FUSE is not installed. Install it: sudo apt install fuse3${NC}"
    exit 1
fi
echo -e "${GREEN}✓ FUSE installed${NC}"

# Check user_allow_other
if ! grep -q "user_allow_other" /etc/fuse.conf 2>/dev/null; then
    echo -e "${YELLOW}⚠ user_allow_other not found in /etc/fuse.conf${NC}"
    echo -e "${YELLOW}  Adding it now (requires sudo)...${NC}"
    echo "user_allow_other" | sudo tee -a /etc/fuse.conf > /dev/null
    echo -e "${GREEN}✓ Added user_allow_other to /etc/fuse.conf${NC}"
else
    echo -e "${GREEN}✓ FUSE configured (user_allow_other)${NC}"
fi

echo ""
read -p "Press Enter to continue..."

# Step 2: Build if needed
echo -e "${YELLOW}[Step 2/6] Building TelegramFUSE...${NC}"

if [ ! -f "./telegramfuse" ]; then
    echo "Building from source..."
    go build -o telegramfuse . || {
        echo -e "${RED}✗ Build failed!${NC}"
        exit 1
    }
    echo -e "${GREEN}✓ Build successful${NC}"
else
    echo -e "${GREEN}✓ Binary already exists${NC}"
fi

echo ""
read -p "Press Enter to continue..."

# Step 3: Stop existing services
echo -e "${YELLOW}[Step 3/6] Cleaning up existing services...${NC}"

if docker ps --format '{{.Names}}' | grep -q jellyfin; then
    echo "Stopping existing Jellyfin..."
    docker stop jellyfin 2>/dev/null
    docker rm jellyfin 2>/dev/null
    echo -e "${GREEN}✓ Jellyfin stopped${NC}"
else
    echo "No existing Jellyfin container found"
fi

if pgrep -f telegramfuse > /dev/null; then
    echo "Stopping existing TelegramFUSE..."
    pkill -9 -f telegramfuse 2>/dev/null
    sleep 1
    echo -e "${GREEN}✓ TelegramFUSE stopped${NC}"
else
    echo "No existing TelegramFUSE process found"
fi

# Clean mount
sudo umount -l "$MOUNT_POINT" 2>/dev/null
rm -rf "$MOUNT_POINT"
mkdir -p "$MOUNT_POINT"
chmod 777 "$MOUNT_POINT"

# Clean cache
rm -f telegramfs.db
rm -rf .telegramfs_cache

echo -e "${GREEN}✓ Cleanup complete${NC}"

echo ""
read -p "Press Enter to continue..."

# Step 4: Start FUSE
echo -e "${YELLOW}[Step 4/6] Starting TelegramFUSE...${NC}"
echo ""

nohup ./telegramfuse </dev/null > /tmp/telegramfs.log 2>&1 &
FUSE_PID=$!
echo "TelegramFUSE started (PID: $FUSE_PID)"

# Wait for mount
echo "Waiting for FUSE mount to be ready..."
for i in {1..20}; do
    sleep 1
    if mountpoint -q "$MOUNT_POINT" 2>/dev/null; then
        echo -e "${GREEN}✓ FUSE mount ready!${NC}"
        break
    fi
    if [ $i -eq 20 ]; then
        echo -e "${RED}✗ Timeout waiting for FUSE mount${NC}"
        echo "Check logs: tail -f /tmp/telegramfs.log"
        exit 1
    fi
done

echo ""
echo "Files in your Telegram channel:"
ls -la "$MOUNT_POINT/" 2>&1

echo ""
read -p "Press Enter to continue to Jellyfin setup..."

# Step 5: Set shared mount propagation
echo -e "${YELLOW}[Step 5/6] Configuring Docker access to FUSE...${NC}"

echo "Setting shared mount propagation..."
sudo mount --make-shared "$MOUNT_POINT"
echo -e "${GREEN}✓ Mount propagation set to shared${NC}"

echo ""
read -p "Press Enter to start Jellyfin..."

# Step 6: Start Jellyfin
echo -e "${YELLOW}[Step 6/6] Starting Jellyfin...${NC}"

docker run -d \
  --name jellyfin \
  --privileged \
  --network host \
  -v $(pwd)/telegramfs:/media \
  -v jellyfin-config:/config \
  -v jellyfin-cache:/cache \
  --device /dev/dri:/dev/dri \
  jellyfin/jellyfin

echo "Waiting for Jellyfin to start..."
sleep 5

# Verify
echo ""
echo -e "${GREEN}╔══════════════════════════════════════════════════════════╗${NC}"
echo -e "${GREEN}║              SETUP COMPLETE! 🎉                        ║${NC}"
echo -e "${GREEN}╚══════════════════════════════════════════════════════════╝${NC}"
echo ""
echo -e "${BLUE}Jellyfin is running at:${NC}"
echo -e "${YELLOW}  http://localhost:8096${NC}"
echo ""
echo -e "${BLUE}Files available in Jellyfin (/media):${NC}"
docker exec jellyfin ls -la /media/ 2>&1 | while read line; do
    echo "  $line"
done

echo ""
echo -e "${BLUE}Next steps:${NC}"
echo "  1. Open http://localhost:8096 in your browser"
echo "  2. Complete the Jellyfin setup wizard"
echo "  3. Add a library with path: /media"
echo "  4. Enjoy streaming your Telegram files!"
echo ""
echo -e "${BLUE}Useful commands:${NC}"
echo "  View FUSE logs:     tail -f /tmp/telegramfs.log"
echo "  Stop everything:    docker stop jellyfin && pkill -f telegramfuse"
echo "  Restart FUSE:       ./run.sh"
echo "  Restart Jellyfin:   docker restart jellyfin"
echo ""
