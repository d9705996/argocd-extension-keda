# Expose the Argo CD UI on http://localhost:<Port> (PowerShell version of port-forward.sh).
# Reconnects automatically when argocd-server restarts (e.g. after hack/ui.sh).
# Usage: .\hack\port-forward.ps1 [-Port 8080]
param([int]$Port = 8080)

$ctx = 'keda-ext'
$b64 = kubectl --context $ctx -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}'
$password = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($b64))

Write-Host "Argo CD UI: http://localhost:$Port"
Write-Host "User: admin   Password: $password"
Write-Host "(Ctrl+C to stop)"
while ($true) {
    kubectl --context $ctx -n argocd port-forward svc/argocd-server "${Port}:80"
    Write-Host "port-forward stopped, reconnecting in 2s..."
    Start-Sleep -Seconds 2
}
