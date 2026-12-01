package policy

import (
	"regexp"
	"runtime"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/prompt"
)

// Decision — результат проверки команды политикой.
type Decision struct {
	Allowed bool
	Risk    prompt.Risk
	Reason  string
}

type pattern struct {
	re     *regexp.Regexp
	reason string
}

var dangerPatternsUnix = []pattern{
	{regexp.MustCompile(`(?i)\brm\s+(-[a-z]*r[a-z]*f|-[a-z]*f[a-z]*r)\b.*\s/(\s|$)`), "rm -rf на корне"},
	{regexp.MustCompile(`(?i)\brm\s+(-[a-z]*r[a-z]*f|-[a-z]*f[a-z]*r)\b.*["']/(\*?)["'](\s|$)`), "rm -rf на корне"},
	{regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f?\s+/\*`), "rm -rf /*"},
	{regexp.MustCompile(`(?i)\brm\b.*--no-preserve-root`), "rm с --no-preserve-root"},
	{regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\b.*\s["']?(~|\$HOME)["']?(\s|$)`), "rm -rf домашней папки"},
	{regexp.MustCompile(`(?i)\bmkfs(\.[a-z0-9]+)?\b`), "форматирование ФС"},
	{regexp.MustCompile(`(?i)\bdd\s+if=.+\s+of=/dev/`), "dd на блочное устройство"},
	{regexp.MustCompile(`(?i)>\s*/dev/sd[a-z]`), "запись в блочное устройство"},
	{regexp.MustCompile(`:\(\)\s*\{\s*:\|\s*:&\s*\}\s*;\s*:`), "fork-бомба"},
	{regexp.MustCompile(`(?i)\bchmod\s+-R\s+0*777\b`), "chmod -R 777"},
	{regexp.MustCompile(`(?i)\bchown\s+-R\s+.*\s+/\b`), "chown -R на корне"},
	{regexp.MustCompile(`(?i)curl\s+[^|]*\|\s*(sudo\s+)?(ba)?sh\b`), "curl | sh"},
	{regexp.MustCompile(`(?i)wget\s+[^|]*\|\s*(sudo\s+)?(ba)?sh\b`), "wget | sh"},
	{regexp.MustCompile(`(?i)\bshutdown\b|\breboot\b|\bhalt\b|\bpoweroff\b`), "shutdown/reboot"},
	{regexp.MustCompile(`(?i)\biptables\s+-F\b`), "сброс iptables"},
	{regexp.MustCompile(`(?i)\bcurl\s+[^|]*\|\s*bash\b`), "curl | bash"},
	{regexp.MustCompile(`(?i)\b(base64|xxd)\s+[^|]*-d\s+[^|]*\|\s*(sudo\s+)?(ba)?sh\b`), "decode | sh"},
	{regexp.MustCompile(`(?i)\bncat\b`), "ncat"},
	{regexp.MustCompile(`(?i)\bsocat\b`), "socat"},
	{regexp.MustCompile(`(?i)\bmount\s+/dev/\S+\s+/etc\b`), "mount на /etc"},
	{regexp.MustCompile(`(?i)\b(insmod|modprobe)\b.*\b.ko\b`), "загрузка kernel module"},
	{regexp.MustCompile(`(?i)\bsetenforce\s+0\b`), "отключение SELinux"},
	{regexp.MustCompile(`(?i)\bvisudo\b`), "visudo"},
	{regexp.MustCompile(`(?i)>\s*/etc/(passwd|shadow|sudoers)`), "запись в /etc/passwd|shadow|sudoers"},
	{regexp.MustCompile(`(?i)\bfind\s+/\s+.*-exec\s+rm\s`), "find / ... -exec rm"},
	{regexp.MustCompile(`(?i)\bxargs\s+rm\s`), "xargs rm"},
}

var suspiciousPatternsUnix = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bsudo\b`),
	regexp.MustCompile(`(?i)\bapt(-get)?\s+(install|remove|purge|upgrade)\b`),
	regexp.MustCompile(`(?i)\b(yum|dnf|pacman)\s+`),
	regexp.MustCompile(`(?i)\bsystemctl\s+(start|stop|restart|enable|disable)\b`),
	regexp.MustCompile(`(?i)\bgit\s+push\b.*--force`),
	regexp.MustCompile(`(?i)\bdocker\s+(rm|rmi|system\s+prune)\b`),
}

var dangerPatternsWindows = []pattern{
	{regexp.MustCompile(`(?i)\bRemove-Item\b.*\b[A-Z]:[\\/]*(\s|$|["'])`), "Remove-Item на корне"},
	{regexp.MustCompile(`(?i)\bformat\s+[A-Z]:\s*(/fs:[a-z]+\s*)?(/q\s*)?(/y\s*)?`), "Форматирование диска"},
	{regexp.MustCompile(`(?i)\bClear-Item\s+HKLM:\\`), "Удаление системного реестра"},
	{regexp.MustCompile(`(?i)\bRemove-ItemProperty\s+HKLM:\\`), "Удаление ключей системного реестра"},
	{regexp.MustCompile(`(?i)\bStop-Computer\b|\bRestart-Computer\b`), "shutdown/reboot"},
	{regexp.MustCompile(`(?i)\bSet-ExecutionPolicy\s+(Bypass|Unrestricted)\b`), "Снятие ограничений PowerShell"},
	{regexp.MustCompile(`(?i)\bDisable-NetFirewallRule\b|\bSet-NetFirewallProfile\s+.*-Enabled\s+False\b`), "Отключение брандмауэра"},
	{regexp.MustCompile(`(?i)\bbcdedit\b`), "изменение boot configuration"},
	{regexp.MustCompile(`(?i)\breg\s+add\s+HKLM\\`), "изменение системного реестра"},
	{regexp.MustCompile(`(?i)\bschtasks\s+.*[/-]create\b`), "создание запланированной задачи"},
	{regexp.MustCompile(`(?i)\bnet\s+user\s+.*\s+/add\b`), "создание учётной записи"},
	{regexp.MustCompile(`(?i)\bpowershell\s+.*-enc(odedcommand)?\s+`), "PowerShell encoded command"},
	{regexp.MustCompile(`(?i)\bbitsadmin\b.*/transfer\b`), "BITS download execution"},
	{regexp.MustCompile(`(?i)\bcertutil\b.*-urlcache\b`), "certutil download"},
	{regexp.MustCompile(`(?i)\bwmic\s+process\s+call\s+create\b`), "WMI process execution"},
	{regexp.MustCompile(`(?i)\btakeown\b`), "take ownership of file/directory"},
	{regexp.MustCompile(`(?i)\b(del|erase)\b[^|;&]*\s[A-Z]:[\\/]*["']?(\s|$)`), "удаление с корня диска"},
	{regexp.MustCompile(`(?i)\b(rd|rmdir)\s+/s\b[^|;&]*\s[A-Z]:[\\/]*["']?(\s|$)`), "удаление каталога с корня диска"},
	{regexp.MustCompile(`(?i)\b(diskpart|vssadmin\s+delete|cipher\s+/w|wbadmin\s+delete)\b`), "разрушение теневых копий или разделов"},
	{regexp.MustCompile(`(?i)\bFormat-Volume\b`), "форматирование тома"},
}

var suspiciousPatternsWindows = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bInvoke-WebRequest\b.*\bInvoke-Expression\b`),
	regexp.MustCompile(`(?i)\biex\s*\(irm\b`),
	regexp.MustCompile(`(?i)\bStop-Service\b`),
	regexp.MustCompile(`(?i)\bRemove-Item\s+.*-Recurse\b`),
	regexp.MustCompile(`(?i)\b(rd|rmdir)\s+/s\b`),
	regexp.MustCompile(`(?i)\bdel\s+/[a-z]*[sfq]\b`),
	regexp.MustCompile(`(?i)\bgit\s+push\b.*--force`),
	regexp.MustCompile(`(?i)\bdocker\s+(rm|rmi|system\s+prune)\b`),
}

// State-changing and network commands get a risk floor independent of the
// model's self-report. The model may raise this floor, never lower it.
var mutatingPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^\s*(?:sudo\s+)?(?:rm|rmdir|mv|cp|chmod|chown|truncate|shred|dd)\b`),
	regexp.MustCompile(`(?i)^\s*(?:sudo\s+)?sed\s+-i\b`),
	regexp.MustCompile(`(?i)^\s*(?:sudo\s+)?git\s+(?:push|commit|reset|clean|checkout|rebase|restore|apply|stash|am)\b`),
	regexp.MustCompile(`(?i)^\s*(?:Remove-Item|Move-Item|Copy-Item|Set-Content|Add-Content|New-Item|Clear-Content|Set-Item|Rename-Item|Stop-Process|robocopy|del|erase|rd|rmdir|ren|rename|mkdir)\b`),
}

var networkPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^\s*(?:curl|wget|Invoke-WebRequest|iwr|Start-BitsTransfer|ftp|nc)\b`),
}

// riskFloor derives the minimum risk from the command itself.
func riskFloor(cmd string) prompt.Risk {
	for _, re := range mutatingPatterns {
		if re.MatchString(cmd) {
			return prompt.RiskMedium
		}
	}
	for _, re := range networkPatterns {
		if re.MatchString(cmd) {
			return prompt.RiskMedium
		}
	}
	return prompt.RiskLow
}

// Evaluate проверяет команду и возвращает решение. Если команда есть в
// dangerPatterns или userDanger — Allowed=false: shell обязан спросить подтверждение
// (или, в --strict, отказать вовсе). Иначе мы лишь корректируем risk.
func Evaluate(cmd string, suggested prompt.Risk, userDanger []string, userSuspicious []string) Decision {
	return evaluate(cmd, suggested, userDanger, userSuspicious, 0)
}

// evaluate — рекурсивное ядро Evaluate. Обёртки (`bash -c`, `cmd /c`,
// `eval`) проверяются по тексту, который они исполнят, а не по внешней
// строке: иначе кавычки скрывали команду от denylist.
func evaluate(cmd string, suggested prompt.Risk, userDanger []string, userSuspicious []string, depth int) Decision {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return Decision{Allowed: false, Risk: prompt.RiskHigh, Reason: "пустая команда"}
	}

	// Сначала проверяем пользовательские опасные паттерны
	for _, pat := range userDanger {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			continue
		}
		if re.MatchString(cmd) {
			return Decision{Allowed: false, Risk: prompt.RiskHigh, Reason: "пользовательское правило безопасности: " + pat}
		}
	}

	dangerPats, suspiciousPats := activePatterns()

	for _, p := range dangerPats {
		if p.re.MatchString(cmd) {
			return Decision{Allowed: false, Risk: prompt.RiskHigh, Reason: p.reason}
		}
	}

	risk := suggested
	if risk == "" {
		risk = prompt.RiskLow
	}
	if floor := riskFloor(cmd); riskRank(floor) > riskRank(risk) {
		risk = floor
	}

	// Вложенная оболочка: опасность внутри кавычек важнее внешней строки.
	if depth < maxNestedDepth {
		for _, inner := range nestedScripts(cmd) {
			d := evaluate(inner, risk, userDanger, userSuspicious, depth+1)
			if !d.Allowed {
				return Decision{Allowed: false, Risk: prompt.RiskHigh, Reason: "вложенная оболочка: " + d.Reason}
			}
			if riskRank(d.Risk) > riskRank(risk) {
				risk = d.Risk
			}
		}
	}

	// Проверяем пользовательские подозрительные паттерны
	for _, pat := range userSuspicious {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			continue
		}
		if re.MatchString(cmd) {
			if risk == prompt.RiskLow {
				risk = prompt.RiskMedium
			}
			break
		}
	}

	// Если уже стал RiskMedium/High, то стандартные правила не переопределят
	if risk == prompt.RiskLow {
		for _, re := range suspiciousPats {
			if re.MatchString(cmd) {
				risk = prompt.RiskMedium
				break
			}
		}
	}
	return Decision{Allowed: true, Risk: risk}
}

// activePatterns отдаёт опасные шаблоны обеих платформ: оболочка не всегда
// совпадает с хостом (Git Bash или WSL на Windows, bash на macOS), а цена
// пропущенной опасной команды выше цены лишнего отказа.
func activePatterns() ([]pattern, []*regexp.Regexp) {
	danger := make([]pattern, 0, len(dangerPatternsUnix)+len(dangerPatternsWindows))
	danger = append(danger, dangerPatternsUnix...)
	danger = append(danger, dangerPatternsWindows...)
	if runtime.GOOS == "windows" {
		return danger, suspiciousPatternsWindows
	}
	return danger, suspiciousPatternsUnix
}

// riskRank нужен, чтобы вложенная команда могла только повысить риск:
// medium внутри `bash -c` не должен понижать высокий внешний.
func riskRank(r prompt.Risk) int {
	switch r {
	case prompt.RiskHigh:
		return 2
	case prompt.RiskMedium:
		return 1
	default:
		return 0
	}
}
