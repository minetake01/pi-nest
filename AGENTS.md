# Pod Harness

- 本番の Hub は、SSH ホスト `raspberrypi5` の systemd サービス `pod-harness-hub.service` で動いている。
- Hub の更新を頼まれたら、`pwsh ./scripts/update-pod-harness.ps1 raspberrypi5 -Deploy` を使う。ノードと GUI はユーザーが自分で更新する。
