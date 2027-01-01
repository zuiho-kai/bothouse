# 共栖的角色、画风与素材来源

“共栖原版”沿用 Bothouse 旧版头像和桌宠造型。三位住户采用社区拟人设定，均非厂商官方角色。当前画面用于原型评审，商业美术尚未定稿。本次整理没有引入外部图片。

## 先认人，再看动作

| 共栖原版 | 换装、缩成头像后仍应认得 | 出处 |
| --- | --- | --- |
| <img src="../web/art/claude-original-hero.webp" height="96" alt="橘在说话"><br>Claude · 橘 | 铜橙长发、琥珀眼、橙花和深色发带。社区常用书作道具。 | [CrossPet 的三人设定](https://github.com/lokicorvus/crosspet/blob/main/docs/prompts/角色生图提示词.md#L66-L106) 记录了温和、爱读书的形象。 |
| <img src="../web/art/gpt-original-hero.webp" height="96" alt="龙娘在思考"><br>GPT · 龙娘 | 银白卷发、浅紫阴影、分节双角、耳侧盘结、白翼和鳞尾。神态沉静。 | [CrossPet 的署名表](https://github.com/lokicorvus/crosspet/blob/main/characters/LICENSE.md) 将“御姐白龙”归于 [ZipZipPipe](https://www.pixiv.net/artworks/148186519)。 |
| <img src="../web/art/deepseek-original-hero.webp" height="96" alt="鲸鱼娘开心地举起手"><br>DeepSeek · 鲸鱼娘 | 海军蓝长发、鲸鳍耳、白色褶边发箍、蓝白女仆裙和鲸尾。开心时动作舒展。 | 鲸鱼娘原型“溟月”出自上善无形（[上善的作品](https://www.pixiv.net/artworks/133568325)）。[ZipZipPipe](https://www.pixiv.net/artworks/148349094) 在此基础上设计了女仆版“大肥鱼”。 |

## 选角色、换造型、选模型

输入框里的**角色**决定和谁聊，**模型**负责生成回复。选中 GPT 龙娘后，仍可用已接入的本机模型对话。换造型会保留角色、模型和会话。

- **外观 → 角色造型**。先选 Claude、GPT 或 DeepSeek，再为这一位选「共栖原版」「日常站姿」或「奇幻绘本」。[造型偏好](../web/portraits.mjs)按账号和角色保存在当前浏览器中。日常站姿沿用原版头像，奇幻绘本使用配套头像和半身像。
- **使用自己的图**。可选 JPEG、PNG 或 WebP。处理后的[本机图片](../web/personal-art.mjs)优先显示，按账号和角色存入当前浏览器的 IndexedDB，不随聊天上传。换设备需重新选择。点「恢复默认」会移除本机图片，显示该角色已选的造型。
- **主题与明暗**。晴空海岸和夜航信号分别用 `coast.webp` 和 `signal.webp`，专注工作隐藏首页场景。界面明暗可独立切换。

## 哪些画面会切换表情

[首页主角和对话侧栏](../web/welcome.mjs)只在「共栖原版」下随活动换图。角色正在回复或执行任务时，显示思考。若最新消息是当前版本的任务完成回执或协作回复，显示开心。其余时候橘和鲸鱼娘用说话图，龙娘用思考图。龙娘闲着也会托腮，任务进度请看状态文字和回执。

首页同框的其他住户用日常站姿。[桌宠小窗](../web/pet.mjs)沿用选定的造型，不跟随首页任务切换表情。

## 直播字幕与预览

在「直播字幕」中选择公开角色。[预览 OBS 字幕页](../web/live.mjs)使用示例台词，三位内置住户展示固定原版立绘，自定义角色显示名字首字。预览不会发布台词或推流。

OBS 浏览器源使用弹窗里的[浏览器源地址](../web/forms.mjs)。点击「发布 20 秒」后，公开画面显示角色名、原版头像或名字首字及手动发布的字幕。到期或读取失败后清屏。预览和公开字幕都不展示本机图片，公开画面也不带预览立绘。

## 仓库里的图从哪里来

在 [web/art](../web/art) 中，将角色前缀、下表动作后缀和 `.webp` 拼成文件名。`-original-hero` 是首批转码沿用的后缀，三人对应的动作各不相同。例如鲸鱼娘平时用 `deepseek-talk.webp`，开心时用 `deepseek-original-hero.webp`。

| 文件前缀 | [旧头像](https://github.com/zuiho-kai/bothouse/blob/b823ac4a08d20aa5cf651f20b8887d287761879f/bridge/web/public/avatars/README.md) | [桌宠目录](https://github.com/zuiho-kai/bothouse/tree/b823ac4a08d20aa5cf651f20b8887d287761879f/plugins/desktop-pet/assets/roles) | 说话 | 思考 | 开心 |
| --- | --- | --- | --- | --- | --- |
| `claude` | `orange.png` | `maomao/memes` | `-original-hero` | `-think` | `-happy` |
| `gpt` | `dragon.png` | `longniang/memes` | `-talk` | `-original-hero` | `-happy` |
| `deepseek` | `whale.png` | `jingyu/memes` | `-talk` | `-think` | `-original-hero` |

- **原版**的 `-original-face.webp` 来自表中旧头像。旧版说明记录了参考 [hunmer/aboutme-pets](https://github.com/hunmer/aboutme-pets#来源与许可)、裁切 `B.png` 和制作圆形头像的过程。表中三种动作来自对应目录的 `说话.png`、`思考.png`、`开心.png`。逐张核对过 3 张头像与 9 张动作图，WebP 解码后的 RGBA 像素与仓库 PNG 一致。
- **日常站姿**的 `-walk.webp` 取自各自目录的 `可爱.png`。三张图的尺寸和透明度通道保留，颜色经过有损压缩。桌宠和日常图的直接来源是 [Bothouse 内置角色](https://github.com/zuiho-kai/bothouse/blob/b823ac4a08d20aa5cf651f20b8887d287761879f/plugins/desktop-pet/BOTHOUSE.md)，与按需下载的上游动作包分开。
- **奇幻绘本**的 `-hero.webp`、`-face.webp` 及两张主题背景为本轮原型制作的生成图和裁切版本，随提交 `85e2596` 加入。再绘和转码均不能证明已获角色商业使用权。

## 署名与发布

[PC2005-cloud/dsh-pet](https://github.com/PC2005-cloud/dsh-pet#许可) 是旧桌宠的代码上游，衍生项目公开时须保留该仓库链接。代码的 MIT 许可不覆盖角色图。[ZipZipPipe 的作品说明](https://www.pixiv.net/artworks/148186519) 要求署名、禁止商用，[大肥鱼声明](https://www.bilibili.com/opus/1247156596114456581) 明确采用 [CC BY-NC-SA 4.0](https://creativecommons.org/licenses/by-nc-sa/4.0/deed.zh-hans)。<!-- privacy-ok -->

使用 [lokicorvus/CrossPet](https://github.com/lokicorvus/crosspet/blob/main/characters/LICENSE.md) 的设定、立绘或衍生素材时，署名 CrossPet 和对应作者，保留来源、许可链接并注明改动，仅限非商业用途，发布改编作品时按相同许可共享。用到 hunmer 的动作包时还应按包内说明署名。仓库可追溯到的 PNG 和上述社区资料分别说明文件来源与设计出处，不能据此推定每张图的完整授权链。商业演示、付费发布或商业直播前，逐项取得相应许可，或换成权利清楚的独立设计与素材。

[大肥鱼小镇](https://github.com/opqopqopqopqa/dsh-feiyu-town/tree/15283cbb7467084223f3170807a3b227f7f160b5) 的出行、日记与明信片，以及 [SillyTavern 的角色表情](https://docs.sillytavern.app/extensions/expression-images/) 随对话变化的做法，仅作交互参考。这里没有取用两者的美术资源。
