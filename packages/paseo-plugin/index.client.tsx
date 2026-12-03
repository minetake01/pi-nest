import { useState } from "react";
import {
  useRpc,
  useSettings,
  type PluginClientContext,
  type PluginTimelineItemProps,
} from "@getpaseo/plugin/client";
import {
  Loading,
  Markdown,
  ScrollView,
  SettingsAction,
  SettingsCard,
  SettingsInput,
  SettingsRow,
  SettingsSection,
  SettingsSelect,
  SettingsSwitch,
  useToast,
} from "@getpaseo/plugin/client/ui";
import {
  ObserverNoteTimelineDataSchema,
  hubStatusRpc,
  type ObserverNoteTimelineData,
} from "./shared/rpc.js";
import { pinestSettings } from "./shared/settings.js";

function ObserverNoteCard({
  item,
}: PluginTimelineItemProps<ObserverNoteTimelineData>) {
  const tags =
    item.data.unitIds.length > 0
      ? `\n\n_Memory: ${item.data.unitIds.join(", ")}_`
      : "";
  return <Markdown>{`**PiNest Memory Recall**\n\n${item.data.content}${tags}`}</Markdown>;
}

function PinestSettingsScreen() {
  const settings = useSettings(pinestSettings);
  const checkHubStatus = useRpc(hubStatusRpc);
  const toast = useToast();
  const [statusText, setStatusText] = useState<string | null>(null);

  if (settings.status === "loading") {
    return <Loading />;
  }
  if (settings.status !== "ready") {
    return (
      <ScrollView>
        <SettingsSection title="PiNest">
          <SettingsCard>
            <SettingsRow label="設定エラー" hint={settings.error} />
            <SettingsAction
              label="リセット"
              actionLabel="初期値に戻す"
              onPress={() => void settings.reset()}
            />
          </SettingsCard>
        </SettingsSection>
      </ScrollView>
    );
  }

  const values = settings.values;
  const savePatch = (patch: Partial<typeof values>) => {
    void settings.save({ ...values, ...patch }, settings.revision);
  };

  return (
    <ScrollView>
      <SettingsSection title="PiNest Hub 接続">
        <SettingsCard>
          <SettingsInput
            label="Hub URL"
            hint="未入力時は環境変数または ~/.pi-nest/runtime-env.json を使用"
            initialValue={values.hubUrl}
            placeholder="http://192.168.1.101:8080"
            onChangeText={(hubUrl) => savePatch({ hubUrl })}
          />
          <SettingsInput
            label="Node Token"
            hint="hub:node スコープを持つトークン"
            initialValue={values.hubToken}
            secureTextEntry
            placeholder="Bearer token"
            onChangeText={(hubToken) => savePatch({ hubToken })}
          />
          <SettingsInput
            label="Node ID"
            hint="イベント記録時のノード識別子"
            initialValue={values.nodeId}
            placeholder="win-main"
            onChangeText={(nodeId) => savePatch({ nodeId })}
          />
          <SettingsAction
            label="接続確認"
            hint={statusText ?? "Hub /healthz への疎通を確認します"}
            actionLabel="テスト"
            onPress={() => {
              void checkHubStatus({}).then((res) => {
                const summary = res.healthy
                  ? `接続 OK (${res.hubUrl} / ${res.nodeId})`
                  : `接続失敗: ${res.error ?? "unknown"}`;
                setStatusText(summary);
                toast.show(summary, {
                  variant: res.healthy ? "success" : "error",
                });
              });
            }}
          />
        </SettingsCard>
      </SettingsSection>

      <SettingsSection title="Memory & MCP">
        <SettingsCard>
          <SettingsSwitch
            label="PiNest MCP サーバーを自動注入"
            hint="memory_search / memory_get / session_* を各エージェントへ公開"
            value={values.injectMcp}
            onValueChange={(injectMcp) => savePatch({ injectMcp })}
          />
          <SettingsSwitch
            label="Global Memory をシステムプロンプトへ注入"
            hint="セッション開始時に curated Global Memory を追加"
            value={values.injectGlobalMemory}
            onValueChange={(injectGlobalMemory) =>
              savePatch({ injectGlobalMemory })
            }
          />
        </SettingsCard>
      </SettingsSection>

      <SettingsSection title="承認ゲート & Observer">
        <SettingsCard>
          <SettingsSelect
            label="承認モード"
            value={values.approvalMode}
            options={[
              { value: "auto_safe", label: "auto_safe（安全な操作を自動承認）" },
              { value: "supervised", label: "supervised（すべて人間が確認）" },
              { value: "allow_all", label: "allow_all（自動許可）" },
              { value: "off", label: "off（Paseo 標準に委譲）" },
            ]}
            onValueChange={(approvalMode) => savePatch({ approvalMode })}
          />
          <SettingsInput
            label="Guard 許可アクション"
            hint="カンマ区切り（例: git.push, gh.pr.create）"
            initialValue={values.guardAllow}
            placeholder="git.push"
            onChangeText={(guardAllow) => savePatch({ guardAllow })}
          />
          <SettingsSelect
            label="記憶想起 Observer"
            value={values.observerMode}
            options={[
              { value: "active", label: "active（タイムラインにノート表示）" },
              { value: "shadow", label: "shadow（Hub に記録のみ）" },
              { value: "off", label: "off（無効）" },
            ]}
            onValueChange={(observerMode) => savePatch({ observerMode })}
          />
        </SettingsCard>
      </SettingsSection>
    </ScrollView>
  );
}

export default function contribute(client: PluginClientContext) {
  const removeSettings = client.addSettingsScreen({
    id: "pi-nest-settings",
    title: "PiNest",
    icon: "Brain",
    Component: PinestSettingsScreen,
  });

  const removeRenderer = client.addTimelineRenderer({
    kind: "observer_note",
    version: 1,
    schema: ObserverNoteTimelineDataSchema,
    Component: ObserverNoteCard,
  });

  return () => {
    removeSettings();
    removeRenderer();
  };
}
