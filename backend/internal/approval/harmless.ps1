# Reads commands, one per line in Base64, and answers each with one line: "harmless",
# or why that cannot be told. It looks at what PowerShell's own parser finds and runs
# nothing. Whatever is not known here is not harmless.
using namespace System.Management.Automation.Language

function Names([string]$text) { $set = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase); foreach ($n in -split $text) { [void]$set.Add($n) }; , $set }

$reading = Names 'Select-Object select Select-String sls Where-Object ? where Sort-Object sort Group-Object group
Measure-Object measure Format-Table ft Format-List fl Out-String Out-Null Get-Content gc cat type Get-ChildItem gci ls dir
Get-Item gi Get-ItemProperty Test-Path Resolve-Path Split-Path Join-Path Get-Location pwd Get-Date Get-Command Get-Process
Get-CimInstance Get-NetTCPConnection Get-FileHash Get-PSDrive Get-Volume ConvertFrom-Json ConvertTo-Json ConvertFrom-Csv
ConvertTo-Csv Compare-Object Write-Output echo Write-Host Get-Member Get-Unique Start-Sleep Set-Location cd Push-Location
Pop-Location New-TimeSpan'
$gitReading = Names 'status log diff show grep ls-files rev-parse rev-list ls-tree merge-base cat-file blame describe shortlog check-ignore diff-tree name-rev for-each-ref show-ref count-objects'
# These can also change something: only the forms that list.
$gitListing = '^(branch( (-a|-r|-v|-vv|--all|--show-current))*|branch --list( [^-]\S*)*|remote( -v)?|worktree list( --porcelain)?|stash list|tag( (-l|--list)( [^-]\S*)*)?|config (--get|--list|-l)( [^-]\S*)*)$'
# Building, testing, formatting and committing. What these run is in the files of the
# project, which a judge does not see either.
$working = @(
	'^go( -C [\w./\\-]+)? (test|vet|build|list|version|env)(?!.*[\s''"]-{1,2}(o|exec|toolexec|overlay|vettool|modfile|w|u|\w*profile|trace|outputdir)\b)( .*)?$'
	'^gofmt( -[lwds])+( [\w./\\*-]+)*$'
	'^cargo (fmt|check|clippy|test|build|metadata|tree)(?!.*[\s''"]--(fix|config|out-dir|artifact-dir|target-dir)\b)( .*)?$'
	'^(pnpm|npm)( --dir [\w./\\-]+)?( run)? (check|test|typecheck|build|lint)$'
	'^git( -C [\w./\\:-]+)? (add|commit)( .*)?$'
	'^git( -C [\w./\\:-]+)? fetch( -q| --quiet| --prune| -p| --all| --tags)*( [\w][\w-]*)*$'
	'^(git|node|python|cargo|rustc|dotnet|docker|pnpm|npm|gh|pwsh) --version$'
)
$programs = Names 'git git.exe rg go gofmt cargo pnpm npm node python rustc dotnet docker gh pwsh'
$settings = Names 'CARGO_TERM_COLOR NO_COLOR RUST_BACKTRACE PYTHONUTF8 PYTHONDONTWRITEBYTECODE PYTHONIOENCODING DOTNET_CLI_UI_LANGUAGE DOTNET_NOLOGO DOTNET_CLI_TELEMETRY_OPTOUT WSL_UTF8 GOOS GOARCH CGO_ENABLED CI'
$properties = Names 'Line Path FullName Name Value Count Length Extension BaseName DirectoryName Id'
$methods = Names 'Substring Trim TrimEnd TrimStart Split Contains StartsWith EndsWith IndexOf LastIndexOf ToString ToLower ToUpper
ToLowerInvariant PadLeft PadRight GetString GetBytes AddDays AddHours AddMinutes AddSeconds ToUniversalTime ToLocalTime ToUnixTimeMilliseconds Restart'
$statics = Names '[Math]::Min [Math]::Max [Math]::Round [Math]::Floor [Math]::Ceiling [Math]::Abs [IO.Path]::GetTempPath [IO.Path]::GetFullPath
[IO.Path]::GetFileName [IO.Path]::GetExtension [IO.Path]::Combine [regex]::Matches [regex]::Match [regex]::Escape [regex]::Replace [regex]::IsMatch
[IO.File]::ReadAllText [IO.File]::ReadAllLines [IO.File]::ReadAllBytes [IO.File]::Exists [string]::Join [string]::IsNullOrEmpty
[Text.UTF8Encoding]::new [Diagnostics.Stopwatch]::StartNew [guid]::NewGuid [array]::IndexOf [uri]::EscapeDataString'
# Turning a value into another type runs its constructor, which can create a file.
$types = Names 'string string[] int int[] long double decimal bool char char[] byte byte[] array object object[] hashtable ordered pscustomobject
datetime timespan version regex xml guid uri void switch Math Console Text.Encoding Text.UTF8Encoding IO.Path IO.File Diagnostics.Stopwatch Collections.Generic.List[string]'
$nodes = Names 'ScriptBlockAst NamedBlockAst PipelineAst PipelineChainAst CommandAst CommandExpressionAst CommandParameterAst
StringConstantExpressionAst ExpandableStringExpressionAst VariableExpressionAst ConstantExpressionAst ArrayLiteralAst ArrayExpressionAst
StatementBlockAst SubExpressionAst ParenExpressionAst BinaryExpressionAst UnaryExpressionAst TernaryExpressionAst MemberExpressionAst
IndexExpressionAst HashtableAst ScriptBlockExpressionAst IfStatementAst ForEachStatementAst ForStatementAst WhileStatementAst DoWhileStatementAst
SwitchStatementAst TryStatementAst CatchClauseAst ThrowStatementAst BreakStatementAst ContinueStatementAst ExitStatementAst ReturnStatementAst
AssignmentStatementAst TypeExpressionAst ConvertExpressionAst TypeConstraintAst InvokeMemberExpressionAst MergingRedirectionAst
FileRedirectionAst FunctionDefinitionAst ParamBlockAst ParameterAst'

# Says what is wrong with a call, or nothing.
function LookAtCall([CommandAst]$call, $own, [string]$whole) {
	$name = $call.GetCommandName()
	if (!$name) { return 'a computed command' }
	# What a function of the command does is looked at where it is defined.
	if ($own.Contains($name)) { return }
	$arguments = @($call.CommandElements | Select-Object -Skip 1)
	# PowerShell takes other dashes for one too.
	$texts = @($arguments | ForEach-Object { $_.Extent.Text -replace '^[\u2013\u2014\u2015]', '-' })
	if ($texts -match '^@[A-Za-z]' -or $texts -contains '--%') { return 'arguments that do not show' }
	if ($programs.Contains($name)) {
		foreach ($argument in $arguments) {
			if ($argument -is [CommandParameterAst] -and !$argument.Argument -or $argument -is [ConstantExpressionAst] -and $argument -isnot [StringConstantExpressionAst]) { continue }
			if ($argument -isnot [StringConstantExpressionAst]) { return "a computed argument for $name" }
			if ($argument.StringConstantType -eq 'BareWord' -and $argument.Value -cne $argument.Extent.Text) { return "a disguised argument for $name" }
		}
		foreach ($form in $working) { if ($call.Extent.Text -cmatch $form) { return } }
	}
	if ($name -eq 'rg') {
		if ($texts -match '^["'']?--(pre|hostname-bin)') { return 'a program for rg' }
		return
	}
	if ($name -in 'git', 'git.exe') {
		if ($texts -cmatch '^["'']?(--ou|--op|--ext|--textc|--filt|-[A-Za-z]*O)') { return 'a program or file for git' }
		$at = 0
		while ($at -lt $texts.Count -and $texts[$at] -cin '-C', '--no-pager') { $at += if ($texts[$at] -ceq '-C') { 2 } else { 1 } }
		$rest = @($texts | Select-Object -Skip $at)
		if ($rest.Count -and $gitReading.Contains($rest[0]) -or ($rest -join ' ') -cmatch $gitListing) { return }
		return "git $($rest | Select-Object -First 1)"
	}
	if ($texts -match '^-(com|ci|cn|ov|outv|pv|pipelinev|ev|errorv|wv|warningv|iv|informationv)') { return 'another machine or a variable by name' }
	if ($name -in 'ForEach-Object', '%', 'foreach') {
		foreach ($argument in $arguments) {
			if ($argument -is [ScriptBlockExpressionAst] -or $argument -is [CommandParameterAst] -and !$argument.Argument) { continue }
			if (!$properties.Contains($argument.Extent.Text)) { return 'a member by name' }
		}
		return
	}
	if ($name -in 'New-Item', 'ni') {
		for ($at = 0; $at -lt $texts.Count - 1; $at++) {
			if ($arguments[$at] -is [CommandParameterAst] -and $texts[$at] -in '-ItemType', '-Type' -and $texts[$at + 1].Trim('''"') -eq 'Directory' -and
				$whole -notmatch '\b(HK\w+|Registry|Function|Alias|Cert|WSMan):') { return }
		}
	}
	if (!$reading.Contains($name)) { return "the command $name" }
}

# Says what in the command is not known to be harmless, or nothing.
function Look([string]$command) {
	$tokens = $null; $errors = $null
	$tree = [Parser]::ParseInput($command, [ref]$tokens, [ref]$errors)
	if ($errors.Count) { return 'a syntax error' }
	$all = $tree.FindAll({ $true }, $true)
	$own = Names ''
	foreach ($node in $all) { if ($node -is [FunctionDefinitionAst]) { [void]$own.Add($node.Name) } }
	foreach ($node in $all) {
		$kind = $node.GetType().Name
		if (!$nodes.Contains($kind)) { return $kind }
		$problem = switch ($kind) {
			'CommandAst' { LookAtCall $node $own $command }
			{ $_ -in 'PipelineAst', 'PipelineChainAst' } { if ($node.Background) { 'a background job' } }
			{ $_ -in 'TypeExpressionAst', 'TypeConstraintAst' } { if (!$types.Contains(($node.TypeName.FullName -replace '^System\.'))) { "the type $($node.TypeName.FullName)" } }
			'BinaryExpressionAst' { if ($node.Operator -eq 'As' -and $node.Right -isnot [TypeExpressionAst]) { 'a computed type' } }
			'UnaryExpressionAst' { if ($node.TokenKind -match 'PlusPlus|MinusMinus' -and ($node.Child -isnot [VariableExpressionAst] -or $node.Child.VariablePath.DriveName)) { 'a change of a property' } }
			'ForEachStatementAst' { if ($node.Variable.VariablePath.DriveName) { 'a loop over a setting' } }
			{ $_ -in 'StringConstantExpressionAst', 'ExpandableStringExpressionAst' } { if ($node.Value -match '^(\\\\|//)[\w.$-]+[\\/]') { 'another machine' } }
			'FileRedirectionAst' { if ($node.Location.Extent.Text -ne '$null') { 'a redirection' } }
			'AssignmentStatementAst' {
				$left = $node.Left.Extent.Text
				if (!($left -match '^\$env:(\w+)$' -and $settings.Contains($Matches[1])) -and
					($left -notmatch '^(\[[\w.\[\]]+\])?\$(script:)?\w+(\s*,\s*\$\w+)*$' -or $left -match 'PSDefaultParameterValues') -and
					$left -notmatch '^\[(System\.)?Console\]::(Output|Input)Encoding$|^\$PSStyle\.OutputRendering$') { "an assignment to $left" }
			}
			'InvokeMemberExpressionAst' {
				$member = $node.Member.Extent.Text; $on = $node.Expression
				if ($node.Static) { if (!$statics.Contains(($on.Extent.Text -replace '^\[System\.', '[') + '::' + $member)) { "$($on.Extent.Text)::$member" } }
				# A file has a Replace too, which overwrites another one: it must be a text.
				elseif (!$methods.Contains($member) -and !($member -eq 'Replace' -and ($on -is [StringConstantExpressionAst] -or $on -is [ExpandableStringExpressionAst] -or
							$on -is [InvokeMemberExpressionAst] -and $on.Member.Extent.Text -in 'Replace', 'ReadAllText', 'Substring', 'Trim', 'ToString', 'ToLower' -or
							$on -is [MemberExpressionAst] -and $on -isnot [InvokeMemberExpressionAst] -and $on.Member.Extent.Text -in 'FullName', 'Line', 'Name', 'Path'))) { "the method $member" }
			}
		}
		if ($problem) { return [string]$problem }
	}
}

$source = [Console]::In; $target = [Console]::Out
while ($null -ne ($line = $source.ReadLine())) {
	$problem = try { Look ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line))) } catch { "an error: $_" }
	$target.WriteLine($(if ($problem) { 'unknown: ' + ("$problem" -replace '\s+', ' ') } else { 'harmless' })); $target.Flush()
}