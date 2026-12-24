package desk

import (
	"os"
	"os/exec"
	"runtime"
)

// toastCommand is the dependency-free OS notification command for goos.
// The scripts (macOS, Windows) read title and body from env
// (CAIRN_TOAST_TITLE/BODY), never from their source, so no text can inject
// code; notify-send takes them as plain argv after "--".
func toastCommand(goos, title, body string) (name string, args []string) {
	switch goos {
	case "darwin":
		return "osascript", []string{"-e",
			`display notification (system attribute "CAIRN_TOAST_BODY") with title (system attribute "CAIRN_TOAST_TITLE")`}
	case "windows":
		// ponytail: WinRT toast through Windows PowerShell under its own
		// AppUserModelID (no shortcut to register); not exercised by CI.
		return "powershell.exe", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", winToast}
	}
	return "notify-send", []string{"-a", "cairn-desk", "--", title, body}
}

const winToast = `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null
$t = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$x = $t.GetElementsByTagName('text')
$x.Item(0).AppendChild($t.CreateTextNode($env:CAIRN_TOAST_TITLE)) > $null
$x.Item(1).AppendChild($t.CreateTextNode($env:CAIRN_TOAST_BODY)) > $null
$n = [Windows.UI.Notifications.ToastNotification]::new($t)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe').Show($n)`

// Toast shows an OS notification and waits for the command (it returns
// quickly). A missing notifier is an error the caller may ignore.
func Toast(title, body string) error { return toast(runtime.GOOS, title, body) }

func toast(goos, title, body string) error {
	title, body = shorten(title, 120), shorten(body, 400)
	name, args := toastCommand(goos, title, body)
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "CAIRN_TOAST_TITLE="+title, "CAIRN_TOAST_BODY="+body)
	return cmd.Run()
}
