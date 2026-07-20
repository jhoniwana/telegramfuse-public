#!/bin/bash

# TelegramFUSE Management Script
# Restart individual services without full setup

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

MOUNT_POINT="./telegramfs"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

show_menu() {
    echo -e "${BLUE}"
    echo "╔══════════════════════════════════════════════════════════╗"
    echo "║           TelegramFUSE Service Manager                  ║"
    echo "╚══════════════════════════════════════════════════════════╝"
    echo -e "${NC}"
    echo "1) Start TelegramFUSE"
    echo "2) Start Jellyfin"
    echo "3) Start both services"
    echo "4) Restart TelegramFUSE"
    echo "5) Restart Jellyfin"
    echo "6) Restart both services"
    echo "7) Check status"
    echo "8) View FUSE logs"
    echo "9) View Jellyfin logs"
    echo "10) Stop all services"
    echo "11) Rescan Jellyfin library"
    echo "0) Exit"
    echo ""
}

check_fuse() {
    if pgrep -f telegramfuse > /dev/null; then
        echo -e "${GREEN}● TelegramFUSE: Running${NC}"
        return 0
    else
        echo -e "${RED}○ TelegramFUSE: Stopped${NC}"
        return 1
    fi
}

check_jellyfin() {
    if docker ps --format '{{.Names}}' | grep -q jellyfin; then
        echo -e "${GREEN}● Jellyfin: Running${NC}"
        return 0
    else
        echo -e "${RED}○ Jellyfin: Stopped${NC}"
        return 1
    fi
}

check_mount() {
    if mountpoint -q "$MOUNT_POINT" 2>/dev/null; then
        echo -e "${GREEN}● FUSE Mount: Active${NC}"
        return 0
    else
        echo -e "${RED}○ FUSE Mount: Inactive${NC}"
        return 1
    fi
}

start_fuse() {
    echo -e "${YELLOW}Starting TelegramFUSE...${NC}"

    # Check if already running
    if pgrep -f telegramfuse > /dev/null && mountpoint -q "$MOUNT_POINT" 2>/dev/null; then
        echo -e "${GREEN}✓ TelegramFUSE is already running${NC}"
        return 0
    fi

    # Stop any existing
    pkill -9 -f telegramfuse 2>/dev/null
    sudo umount -l "$MOUNT_POINT" 2>/dev/null
    sleep 1

    # Clean
    rm -f telegramfs.db
    rm -rf .telegramfs_cache

    # Recreate mount point
    rm -rf "$MOUNT_POINT"
    mkdir -p "$MOUNT_POINT"
    chmod 777 "$MOUNT_POINT"

    # Start
    nohup ./telegramfuse </dev/null > /tmp/telegramfs.log 2>&1 &
    echo "TelegramFUSE PID: $!"

    # Wait for mount
    echo "Waiting for mount..."
    for i in {1..15}; do
        sleep 1
        if mountpoint -q "$MOUNT_POINT" 2>/dev/null; then
            echo -e "${GREEN}✓ TelegramFUSE started successfully${NC}"
            echo ""
            echo "Files:"
            ls -la "$MOUNT_POINT/" 2>&1
            return 0
        fi
    done

    echo -e "${RED}✗ Timeout waiting for mount${NC}"
    echo "Check logs: tail -f /tmp/telegramfs.log"
}

start_jellyfin() {
    echo -e "${YELLOW}Starting Jellyfin...${NC}"

    # Check if already running
    if docker ps --format '{{.Names}}' | grep -q jellyfin; then
        echo -e "${GREEN}✓ Jellyfin is already running${NC}"
        return 0
    fi

    # Remove old container if exists
    docker rm jellyfin 2>/dev/null

    docker run -d \
      --name jellyfin \
      --privileged \
      --network host \
      -v $(pwd)/telegramfs:/media \
      -v jellyfin-config:/config \
      -v jellyfin-cache:/cache \
      --device /dev/dri:/dev/dri \
      jellyfin/jellyfin

    echo "Waiting for Jellyfin..."
    sleep 5

    if docker ps --format '{{.Names}}' | grep -q jellyfin; then
        echo -e "${GREEN}✓ Jellyfin started successfully${NC}"
        echo "Access: http://localhost:8096"
    else
        echo -e "${RED}✗ Jellyfin failed to start${NC}"
        docker logs jellyfin 2>&1 | tail -20
    fi
}

restart_fuse() {
    echo -e "${YELLOW}Restarting TelegramFUSE...${NC}"

    # Stop existing
    pkill -9 -f telegramfuse 2>/dev/null
    sudo umount -l "$MOUNT_POINT" 2>/dev/null
    sleep 2

    # Clean
    rm -f telegramfs.db
    rm -rf .telegramfs_cache

    # Recreate mount point
    rm -rf "$MOUNT_POINT"
    mkdir -p "$MOUNT_POINT"
    chmod 777 "$MOUNT_POINT"

    # Start
    nohup ./telegramfuse </dev/null > /tmp/telegramfs.log 2>&1 &
    echo "TelegramFUSE PID: $!"

    # Wait for mount
    echo "Waiting for mount..."
    for i in {1..15}; do
        sleep 1
        if mountpoint -q "$MOUNT_POINT" 2>/dev/null; then
            echo -e "${GREEN}✓ TelegramFUSE restarted successfully${NC}"
            echo ""
            echo "Files:"
            ls -la "$MOUNT_POINT/" 2>&1
            return 0
        fi
    done

    echo -e "${RED}✗ Timeout waiting for mount${NC}"
    echo "Check logs: tail -f /tmp/telegramfs.log"
}

restart_jellyfin() {
    echo -e "${YELLOW}Restarting Jellyfin...${NC}"

    docker stop jellyfin 2>/dev/null
    docker rm jellyfin 2>/dev/null
    sleep 2

    docker run -d \
      --name jellyfin \
      --privileged \
      --network host \
      -v $(pwd)/telegramfs:/media \
      -v jellyfin-config:/config \
      -v jellyfin-cache:/cache \
      --device /dev/dri:/dev/dri \
      jellyfin/jellyfin

    echo "Waiting for Jellyfin..."
    sleep 5

    if docker ps --format '{{.Names}}' | grep -q jellyfin; then
        echo -e "${GREEN}✓ Jellyfin restarted successfully${NC}"
        echo "Access: http://localhost:8096"
    else
        echo -e "${RED}✗ Jellyfin failed to start${NC}"
        docker logs jellyfin 2>&1 | tail -20
    fi
}

stop_all() {
    echo -e "${YELLOW}Stopping all services...${NC}"

    docker stop jellyfin 2>/dev/null
    docker rm jellyfin 2>/dev/null
    pkill -9 -f telegramfuse 2>/dev/null
    sudo umount -l "$MOUNT_POINT" 2>/dev/null

    echo -e "${GREEN}✓ All services stopped${NC}"
}

rescan_library() {
    echo -e "${YELLOW}Triggering Jellyfin library scan...${NC}"

    if ! docker ps --format '{{.Names}}' | grep -q jellyfin; then
        echo -e "${RED}✗ Jellyfin is not running${NC}"
        return 1
    fi

    # Use Jellyfin API to trigger scan
    # First get the API key from config
    API_KEY=$(docker exec jellyfin cat /config/config/system.xml 2>/dev/null | grep -oP '(?<=<StartupWizardCompleted>).*?(?=</StartupWizardCompleted)')

    if [ -z "$API_KEY" ]; then
        echo -e "${YELLOW}API key not found. You may need to complete setup first.${NC}"
        echo "Alternatively, go to Dashboard → Libraries → Scan Library manually"
    else
        curl -s -X POST "http://localhost:8096/Library/Refresh" > /dev/null 2>&1
        echo -e "${GREEN}✓ Library scan triggered${NC}"
    fi
}

view_fuse_logs() {
    echo -e "${YELLOW}TelegramFUSE Logs (Ctrl+C to exit):${NC}"
    tail -f /tmp/telegramfs.log
}

view_jellyfin_logs() {
    echo -e "${YELLOW}Jellyfin Logs (Ctrl+C to exit):${NC}"
    docker logs -f jellyfin 2>&1
}

show_status() {
    echo -e "${BLUE}=== Service Status ===${NC}"
    echo ""
    check_fuse
    check_mount
    check_jellyfin
    echo ""

    if mountpoint -q "$MOUNT_POINT" 2>/dev/null; then
        echo -e "${BLUE}=== Files in FUSE Mount ===${NC}"
        ls -la "$MOUNT_POINT/" 2>&1
        echo ""
    fi

    if docker ps --format '{{.Names}}' | grep -q jellyfin; then
        echo -e "${BLUE}=== Files Visible to Jellyfin ===${NC}"
        docker exec jellyfin ls -la /media/ 2>&1
    fi
}

# Main loop
while true; do
    show_menu
    read -p "Select option [0-11]: " choice

    case $choice in
        1) start_fuse ;;
        2) start_jellyfin ;;
        3) start_fuse && start_jellyfin ;;
        4) restart_fuse ;;
        5) restart_jellyfin ;;
        6) restart_fuse && restart_jellyfin ;;
        7) show_status ;;
        8) view_fuse_logs ;;
        9) view_jellyfin_logs ;;
        10) stop_all ;;
        11) rescan_library ;;
        0) echo "Exiting..."; exit 0 ;;
        *) echo -e "${RED}Invalid option${NC}" ;;
    esac

    echo ""
    read -p "Press Enter to continue..."
    clear
done
