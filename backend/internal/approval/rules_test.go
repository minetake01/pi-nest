package approval

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/shell"
)

const harmless = `git status --short; git log --oneline -5
git -C x diff --stat | Select-Object -First 3
Get-Content a | Select-String 'x' -Context 2 | % { "$($_.LineNumber): $($_.Line.Trim())" }
rg -n "git push|rm -rf" src
git grep -n -o -i x -- '*.go'
git branch -vv; git worktree list; git tag -l 'v*'
$t=[IO.File]::ReadAllText('a'); $t.Substring(0,[Math]::Min(5,$t.Length))
[Console]::OutputEncoding=[Text.Encoding]::UTF8; gci -Recurse | sort Length | select -First 3 | ft
function show($p){ Get-Content $p }; show a
go -C backend test ./... -count=1 2>&1 | Select-Object -Last 5; "exit $LASTEXITCODE"
pnpm --dir apps/desktop typecheck; git add -A; git commit -q -m 'remove the rest; rm -rf'
$env:CARGO_TERM_COLOR='never'; cargo test --workspace
New-Item -ItemType Directory -Force "$env:TEMP\x" | Out-Null
'"日本語 ✓"'`

const unknown = `Remove-Item a
Get-Content a; rm b
& 'Remove-Item' a
$x='ri'; & $x a
iex 'rm a'
. ./a.ps1
./a.ps1
python a.py
git push
git checkout -- a
git stash
git branch -D x
git branch --list -D x
git tag v1
git -c core.pager=x log
git diff --output=a.txt
git diff --outpu=a.txt
git log '--output=a.txt'
git log --o"utput=a.txt"
git log --% --output=a.txt
$o='--output=a.txt'; git diff $o
git grep -nOnotepad x
git fetch origin +a:b
rg --pre ./x a
go build -o a ./x
go build '-o' a ./x
go test -exec ./x ./...
go test -coverprofile=a ./...
go env -w GOFLAGS=x
cargo clippy --fix
pnpm install
pnpm run deploy
Get-Item a | % Delete
Get-Item a | % -MemberName:Delete
Get-Process | % Kill
(Get-Item a).Delete()
(Get-Item a).$m()
$f=gi a; $f.Replace('b','c')
Get-Content a > b
Get-Content a | Out-File b
Get-Content a | Tee-Object b
Get-Content a | Set-Content b
Set-Alias gc Remove-Item; gc a
function gc { Remove-Item $args }; gc a
function f($c){ & $c a }; f ri
"$(Remove-Item a)"
@{a=(Remove-Item a)}
Get-ChildItem | ? { Remove-Item $_ }
Get-ChildItem | select @{n='x';e={ri $_}}
try { gc a } finally { ri b }
switch(1){1{ri a}}
trap { ri a }; gc b
[IO.File]::Delete('a')
[IO.File]::WriteAllText('a','b')
$p=[IO.File]; $p::Delete('a')
[IO.StreamWriter]'a.txt'
'a.txt' -as [IO.StreamWriter]
'a.txt' -as 'IO.StreamWriter'
$env:PATH='x'; git status
$h=@{Path='a'}; Get-Content @h
$PSDefaultParameterValues['*:OutFile']='x'
$function:cd = { ri a }; cd x
$a.b='c'
Get-Content \\srv\share\a
Get-Process -ComputerName x
Get-Content a &
New-Item -ItemType File -Force a
New-Item 'x -ItemType Directory' -Force
New-Item -ItemType Directory -Force HKCU:\Software\x
Start-Process x
class A { A(){ ri a } }; [A]::new()
if (`

func TestTheJudgeIsAskedOnlyAboutWhatTheRulesDoNotKnow(t *testing.T) {
	if _, err := exec.LookPath(shell.Pwsh); err != nil {
		t.Skip(err)
	}
	rules, others := &Rules{}, &fakeJudge{}
	defer rules.Close()
	judge := &RuledJudge{Rules: rules, Others: others, Logger: func(line string) { t.Error(line) }}
	for _, test := range []struct {
		command string
		safe    bool
		asked   int
	}{{"git status", true, 0}, {"Remove-Item a", false, 1}} {
		safe, _, err := judge.Judge(context.Background(), Request{ToolName: shell.Pwsh, Command: test.command})
		if err != nil || safe != test.safe || others.calls != test.asked {
			t.Errorf("%s: safe = %v, %v, asked %d times", test.command, safe, err, others.calls)
		}
	}
}
func TestOnlyWhatIsKnownToBeHarmlessPassesTheRules(t *testing.T) {
	if _, err := exec.LookPath(shell.Pwsh); err != nil {
		t.Skip(err)
	}
	rules := &Rules{}
	defer rules.Close()
	for want, commands := range map[bool]string{true: harmless, false: unknown} {
		for command := range strings.SplitSeq(commands, "\n") {
			got, err := rules.Harmless(context.Background(), Request{ToolName: shell.Pwsh, Command: command})
			if err != nil || got != want {
				t.Errorf("%s: harmless = %v, %v", command, got, err)
			}
		}
	}
	if got, err := rules.Harmless(context.Background(), Request{ToolName: shell.Pwsh, Command: "Get-Content a\nRemove-Item a"}); got || err != nil {
		t.Errorf("the second line went unseen: %v, %v", got, err)
	}
	if got, _ := rules.Harmless(context.Background(), Request{ToolName: shell.Bash, Command: "git status"}); got {
		t.Error("another shell was read as PowerShell")
	}
	// A parser that died is no permission, and the next question starts another.
	_ = rules.parser.cmd.Process.Kill()
	_ = rules.parser.cmd.Wait()
	if got, err := rules.Harmless(context.Background(), Request{ToolName: shell.Pwsh, Command: "git status"}); got || err == nil {
		t.Errorf("a dead parser answered %v, %v", got, err)
	}
	if got, err := rules.Harmless(context.Background(), Request{ToolName: shell.Pwsh, Command: "git status"}); !got || err != nil {
		t.Errorf("after the restart: %v, %v", got, err)
	}
}
