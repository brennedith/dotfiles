# Personal aliases

alias rmrf="rm -rf"

# External IP
alias myip="curl https://ipinfo.io | jq"

# Kill user
function killme() {
  echo "Kill ALL processes owned by $(whoami)? This kills your shell and terminal too. [y/N]"
  read -r answer
  if [ "$answer" = "y" ] || [ "$answer" = "Y" ]; then
    pkill -KILL -u "$(whoami)"
  fi
}

# Exit
alias e=exit

# Git
alias g-="git checkout -"
alias gs="git status"
alias gbranch="git branch | cat"
alias gslist="git stash list"
function gstemp() {
  git stash push -u -m "$(git branch --show-current)-$(date -u "+%Y-%m-%dT%H:%M:%SZ")"
}
alias gspush="git stash push -u -m"
alias gspop="git stash pop"
alias gundo="git reset HEAD~1"
alias gdiscard="git reset --hard"
alias gco="git checkout"
alias gcb="git checkout -b"
alias ga="git add"
alias gcm="git commit -m"

function gmain() {
  git checkout main
  if [ $? -ne 0 ]; then
    git checkout master
  fi
}
function gnew() {
  if [ -z "${1:-}" ]; then
    echo "usage: gnew <branch>" >&2
    return 1
  fi
  if [ -n "$(git status --porcelain)" ]; then
    echo "gnew: tree is dirty" >&2
    return 1
  fi
  git fetch origin
  local base="main"
  if ! git rev-parse --verify --quiet origin/main >/dev/null; then
    base="master"
  fi
  git checkout "$base" || return 1
  git reset --hard "origin/$base" || return 1
  git checkout -b "$1"
}
function gpush() {
  git push --no-verify
  if [ $? -eq 128 ]; then
    git push -u origin "$(git rev-parse --abbrev-ref HEAD)" --no-verify
  fi
}
function gpushf() {
  git push -f --no-verify
  if [ $? -eq 128 ]; then
    git push -u origin "$(git rev-parse --abbrev-ref HEAD)" -f --no-verify
  fi
}
function gpull() {
  git pull
  if [ $? -ne 0 ]; then
    git pull -u origin "$(git rev-parse --abbrev-ref HEAD)"
  fi
}
function gprune() {
  git remote | grep -qx origin && git remote prune origin
  local current="$(git rev-parse --abbrev-ref HEAD)"
  git branch --format='%(refname:short)' --merged | grep -v -E '^(main|master)$' | grep -v -x "$current" | xargs -r -n 1 git branch -d
}
function gpurge() {
  local current="$(git rev-parse --abbrev-ref HEAD)"
  git branch --format='%(refname:short)' | grep -v -E '^(main|master)$' | grep -v -x "$current" | xargs -r -n 1 git branch -D
}
function grebase() {
  git fetch origin
  git rebase main || git rebase master
}
function gresync() {
  git fetch origin
  if git rev-parse --verify --quiet origin/main >/dev/null; then
    git rebase origin/main
  else
    git rebase origin/master
  fi
}
function gac() {
  git add .
  if [ -n "$1" ]; then
    git commit -m "$1"
  else
    git commit -m "fix: minor improvements"
  fi
}
function glines(){
  git ls-files | while read f; do git blame -w --line-porcelain -- "$f" | grep -I '^author '; done | sort -f | uniq -ic | sort -n
}
function gcommits(){
  git shortlog -s -n --all --no-merges
}


# NPM
function npmi() {
  if [ -f "pnpm-lock.yaml" ]; then
    pnpm install
  elif [ -f "yarn.lock" ]; then
    yarn install
  else
    npm install
  fi
}
alias rnpm="rm -fr node_modules; npmi"

# Append the source line for this file to ~/.zshrc
function sync-aliases() {
  local self="${1:-}"
  if [ -z "$self" ]; then
    if [ -n "${BASH_SOURCE[0]:-}" ]; then
      self="${BASH_SOURCE[0]}"
    else
      self="${(%):-%x}"
    fi
  fi
  self="$(cd -- "$(dirname -- "$self")" && pwd)/$(basename -- "$self")"
  local zshrc="$HOME/.zshrc"
  if [ ! -f "$zshrc" ]; then
    echo "no .zshrc at $zshrc"
    return 1
  fi
  local line="source \"$self\""
  if grep -qF "$line" "$zshrc"; then
    echo "already in $zshrc: $line"
    return 0
  fi
  printf '%s\n' "$line" >> "$zshrc"
  echo "appended to $zshrc: $line"
}
