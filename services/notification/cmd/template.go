package main

// Inline styles preserve the site's palette and square visual treatment in
// email clients that strip stylesheets, custom fonts, or gradients.
const emailTemplateHTML = `
<!doctype html>
<html lang="ru">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>{{.Title}}</title>
</head>
<body style="margin:0;background:#faf9f6;color:#1a2525;font-family:Lora,Georgia,serif">
	<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#faf9f6">
		<tr><td align="center" style="padding:28px 14px">
			<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:560px;border:1px solid #bdd5d1;background:#fffefa">
				<tr><td aria-hidden="true" style="height:5px;font-size:0;background:#008080"></td></tr>
				<tr><td style="padding:28px 24px 24px">
					<p style="margin:0 0 14px;color:#008080;font-size:30px;font-weight:600;line-height:1.15">{{.Brand}}</p>
					<h1 style="margin:0 0 18px;font-size:23px;font-weight:500;line-height:1.2;color:#008080">{{.Title}}</h1>
					{{if .CustomerName}}<p style="margin:0 0 12px;font-size:17px;line-height:1.5">Здравствуйте, {{.CustomerName}}!</p>{{end}}
					{{if .GroupName}}
						<p style="margin:0 0 20px;font-size:17px;line-height:1.5">Вы добавлены в группу «{{.GroupName}}». Войдите в личный кабинет, чтобы присоединиться к чату в Телемосте.</p>
					{{end}}
					{{if .CalendarName}}
						<p style="margin:0 0 20px;font-size:17px;line-height:1.5">Расписание группы «{{.CalendarName}}» доступно по личной ссылке. Сохраните её, чтобы следить за занятиями.</p>
					{{end}}
					{{if .CourseNames}}
						<p style="margin:0 0 8px;font-size:17px;line-height:1.5">Вам доступны курсы:</p>
						<ul style="margin:0 0 18px;padding-left:22px;font-size:17px;line-height:1.5">
							{{range .CourseNames}}<li>{{.}}</li>{{end}}
						</ul>
						<p style="margin:0 0 20px;color:#4a5d5d;font-size:16px;line-height:1.5">Логин и пароль от Moodle доступны в личном кабинете.</p>
					{{end}}
					{{if .Code}}
						<p style="margin:0 0 10px;font-size:17px">Введите этот код в форме регистрации. Он действует 20 минут.</p>
						<p style="margin:0 0 18px;font-size:30px;font-weight:700;letter-spacing:0.14em">{{.Code}}</p>
						<p style="margin:0;font-size:15px">Если вы не начинали регистрацию, письмо можно оставить без ответа.</p>
					{{end}}
					{{if .Body}}<p style="white-space:pre-line;font-size:17px">{{.Body}}</p>{{end}}
					{{if .ActionURL}}
					<p style="margin:0 0 18px">
						<a href="{{.ActionURL}}" style="display:inline-block;padding:12px 19px;border:1px solid #008080;background:#008080;color:#ffffff;text-decoration:none;font-size:16px;line-height:1.3">{{.ActionLabel}}</a>
					</p>
					{{end}}
					{{if .MoodleURL}}
						<p style="margin:0;font-size:15px;line-height:1.5"><a href="{{.MoodleURL}}" style="color:#008080;text-decoration:underline">Открыть Moodle</a></p>
					{{end}}
				</td></tr>
				<tr><td style="padding:12px 24px;border-top:1px solid #bdd5d1;background:#f1f7f5;font-size:14px">
					<a href="{{.SiteURL}}" style="color:#008080;text-decoration:underline">{{.Brand}}</a>
				</td></tr>
			</table>
		</td></tr>
	</table>
</body>
</html>
`
