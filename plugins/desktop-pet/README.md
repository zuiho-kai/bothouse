# dsh-pet 🐾

一只住在 DeepSeek Harness 里的桌面宠物，一百余个透明动画，可多开、能上桌面。

在 bothouse 版里，把鼠标停在桌宠头发上片刻，或轻点头顶，它会开心。想看它的名字，可以把鼠标移到脸或身体上。单击是安静的。快速连点脸或身体时，桌宠会在第二下吓一跳，开启点击音效时同时响一声。慢拖可以挪位置，快速拖甩会出现一次回弹。想玩弹弓，点一下后迅速再次按住，拉开再松手。

安装与完整文档：**<https://github.com/PC2005-cloud/dsh-pet>**

Right-click the desktop pet and choose **Menu language…** to open the language picker. Choose **System**, **English**, or **中文**, then save. The tray and right-click menus update when the desktop helper reloads. Refresh the standalone settings page to see it in the selected language. **System** uses the desktop language for Electron and the browser language for the settings page. See the [bothouse desktop pet guide](../../docs/plugins/desktop-pet.md) for the configuration-file option.

For **Local rehearsal** on Windows or Linux, install eSpeak NG or classic eSpeak and restart the desktop pet from a new terminal. The pet looks for `espeak` on PATH first, then `espeak-ng` if the first command is missing. You can keep the original executable name. On macOS the pet uses the built-in `say` command.

Run `bothouse-pet start --live` (or `node lib/standalone.js start --live` after bundling) to start only the saved local rehearsal. Use `bothouse pet start --live --room <name>` to check a room’s public model. Running the plugin directly gives manual playback without room settings. Open the printed `playerUrl` in a browser or OBS. The process stays in the foreground until Ctrl+C. [Rehearsal settings and model status](../../docs/platforms/livestream.md#live-only-rehearsal)

To use the pet in OBS, add the transparent overlay as a **Browser Source**. The [OBS overlay guide](BOTHOUSE.md#obs-overlay) lists the URL and subtitle options.

许可：代码 MIT；素材禁止商用；二创在公开渠道须署名（同上链接）。
