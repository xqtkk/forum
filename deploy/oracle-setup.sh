#!/usr/bin/env bash
# Installs or updates the forum on an Oracle Cloud (or any Ubuntu) server.
#
# First run:  installs Docker, opens ports 80/443, downloads the forum,
#             asks for the Gmail settings, starts it with HTTPS and creates
#             the administrator account.
# Later runs: downloads the latest code and restarts with it. The database,
#             uploads and settings are kept.
#
# Usage:  bash oracle-setup.sh
set -euo pipefail

REPO_URL="${REPO_URL:-https://github.com/xqtkk/forum.git}"
BRANCH="${BRANCH:-main}"
APP_DIR="${APP_DIR:-$HOME/forum}"

say() { printf '\n\033[1;32m==> %s\033[0m\n' "$*"; }
fail() { printf '\n\033[1;31mError: %s\033[0m\n' "$*" >&2; exit 1; }

[ "$(id -u)" -ne 0 ] || fail "run this as the normal user (ubuntu), not as root"
command -v sudo >/dev/null || fail "sudo is required"

say "Installing system packages"
sudo apt-get update -qq
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq git curl ca-certificates iptables-persistent >/dev/null

if ! command -v docker >/dev/null; then
  say "Installing Docker"
  curl -fsSL https://get.docker.com | sudo sh >/dev/null
fi
sudo systemctl enable --now docker >/dev/null

# Building the forum needs more memory than the 1 GB micro servers have.
mem_kb=$(awk '/MemTotal/ {print $2}' /proc/meminfo)
if [ "$mem_kb" -lt 3000000 ] && ! swapon --show | grep -q .; then
  say "Adding 2 GB of swap (small server)"
  sudo fallocate -l 2G /swapfile
  sudo chmod 600 /swapfile
  sudo mkswap /swapfile >/dev/null
  sudo swapon /swapfile
  grep -q '^/swapfile' /etc/fstab || echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab >/dev/null
fi

say "Opening ports 80 and 443 in the server firewall"
# Oracle's Ubuntu images reject everything except SSH by default.
for port in 80 443; do
  sudo iptables -C INPUT -p tcp --dport "$port" -m state --state NEW -j ACCEPT 2>/dev/null ||
    sudo iptables -I INPUT 1 -p tcp --dport "$port" -m state --state NEW -j ACCEPT
done
sudo netfilter-persistent save >/dev/null 2>&1 || true
if command -v ufw >/dev/null && sudo ufw status | grep -q "Status: active"; then
  sudo ufw allow 80/tcp >/dev/null
  sudo ufw allow 443/tcp >/dev/null
fi

if [ -d "$APP_DIR/.git" ]; then
  say "Downloading the latest code"
  git -C "$APP_DIR" fetch -q origin "$BRANCH"
  git -C "$APP_DIR" checkout -q "$BRANCH"
  git -C "$APP_DIR" reset -q --hard "origin/$BRANCH"
else
  say "Downloading the forum"
  git clone -q --branch "$BRANCH" "$REPO_URL" "$APP_DIR"
fi
cd "$APP_DIR"

first_run=0
if [ ! -f .env ]; then
  first_run=1
  say "Settings"
  ip=$(curl -fsS -4 https://api.ipify.org || curl -fsS -4 https://ifconfig.me) || fail "could not find this server's public IP"
  default_domain="${ip//./-}.sslip.io"
  echo "The forum address will be https://$default_domain"
  read -r -p "Press Enter to use it, or type your own domain: " domain
  domain="${domain:-$default_domain}"
  echo
  echo "Registration emails are sent from a Gmail account."
  echo "Create an app password at https://myaccount.google.com/apppasswords (2-Step Verification must be on)."
  read -r -p "Gmail address: " gmail
  [[ "$gmail" == *@* ]] || fail "that does not look like an email address"
  read -r -s -p "App password (16 letters, input is hidden): " app_password
  echo
  app_password="${app_password// /}"
  [ ${#app_password} -eq 16 ] || fail "a Google app password has 16 letters"
  umask 077
  cat > .env <<EOF
FORUM_DOMAIN=$domain
SESSION_TTL=24h
SMTP_HOST=smtp.gmail.com
SMTP_PORT=587
SMTP_FROM=$gmail
SMTP_USER=$gmail
SMTP_PASSWORD=$app_password
EOF
  echo "Saved to $APP_DIR/.env (readable only by you)."
fi
domain=$(grep '^FORUM_DOMAIN=' .env | cut -d= -f2)

say "Building and starting (the first build takes a few minutes)"
sudo docker compose up -d --build --remove-orphans
sudo docker image prune -f >/dev/null

say "Waiting for the HTTPS certificate"
ok=0
for _ in $(seq 1 40); do
  if curl -fsS -o /dev/null --max-time 5 "https://$domain/"; then ok=1; break; fi
  sleep 3
done
if [ "$ok" -ne 1 ]; then
  echo "The forum does not answer on https://$domain yet."
  echo "Check that ports 80 and 443 are open in the Oracle security list (see DEPLOY_ORACLE_RU.md, step 3),"
  echo "then look at the logs: cd $APP_DIR && sudo docker compose logs --tail 50"
  exit 1
fi

if [ "$first_run" -eq 1 ]; then
  say "Creating the administrator account"
  sudo docker compose exec -T forum /app/forum-manage -create-admin | tee "$HOME/forum-admin.txt"
  chmod 600 "$HOME/forum-admin.txt"
  echo "(Also saved to ~/forum-admin.txt. Keep it: the password is random and is shown only once.)"
fi

say "Done: https://$domain"
