# Builds the Docker image and starts the forum container on Windows.
# Usage: .\docker.ps1        (build and start)
#        .\docker.ps1 down   (stop and remove the container; data is kept)
#        .\docker.ps1 clean  (also remove the image and the data volumes)
param([string]$Action = "up")
$ErrorActionPreference = "Stop"
$image = "forum:latest"; $name = "forum"
switch ($Action) {
  "up" {
    docker image build -t $image .
    docker container rm -f $name 2>$null | Out-Null
    docker container run -d --name $name -p 4000:4000 -v forum-data:/data -v forum-uploads:/app/uploads $image
    Write-Host "Forum is running on https://localhost:4000 (self-signed certificate)"
    docker ps -a --filter "name=$name"
  }
  "down"  { docker container rm -f $name }
  "clean" { docker container rm -f $name; docker image rm $image; docker image prune -f; docker volume rm forum-data forum-uploads }
  default { Write-Error "Unknown action $Action (use up, down or clean)" }
}
