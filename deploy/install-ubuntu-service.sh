#!/usr/bin/env bash
set -euo pipefail

# Installer for running agy-telegram-linux as an Ubuntu systemd service (as root).
# Run from the directory containing agy-telegram-linux and config.yaml:
#   chmod +x deploy/install-ubuntu-service.sh
#   ./deploy/install-ubuntu-service.sh

SERVICE_NAME="agy-telegram"
INSTALL_DIR="/opt/agy-telegram"

if [[ ! -f "./agy-telegram-linux" ]]; then
  echo "Error: ./agy-telegram-linux not found in current directory."
  exit 1
fi

if [[ ! -f "./config.yaml" ]]; then
  echo "Error: ./config.yaml not found. Copy config.example.yaml to config.yaml first."
  exit 1
fi

echo "Installing ${SERVICE_NAME} to ${INSTALL_DIR} (user: root)..."
mkdir -p "${INSTALL_DIR}"
cp ./agy-telegram-linux "${INSTALL_DIR}/agy-telegram-linux"
cp ./config.yaml "${INSTALL_DIR}/config.yaml"
chmod +x "${INSTALL_DIR}/agy-telegram-linux"
chmod 600 "${INSTALL_DIR}/config.yaml"
chown -R root:root "${INSTALL_DIR}"

cp ./deploy/agy-telegram.service "/etc/systemd/system/${SERVICE_NAME}.service"

systemctl daemon-reload
systemctl enable --now "${SERVICE_NAME}"

echo ""
echo "Service installed and started!"
echo "Check status : systemctl status ${SERVICE_NAME}"
echo "Follow logs  : journalctl -u ${SERVICE_NAME} -f"
