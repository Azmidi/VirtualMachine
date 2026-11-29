# Setting up Mirage on your computer

Hi! Thanks for helping me test this.

**What this is:** Mirage is a little app I'm trying out. Once it's installed on your Windows computer, it lets me see and control your screen from my phone or laptop, like a remote helper, so I can check that it works. You stay in control: you can close the app or uninstall it any time.

It only does something while I'm actually connected, and only one person can connect at a time.

## What you'll need from me

I'll send you two things separately (they're like a web address and a key):

1. A **relay address** (looks like `https://something.onrender.com`)
2. A **relay token** (a long string of letters and numbers)

## Install steps (about 5 minutes)

1. Unzip the file I sent, **mirage-windows.zip** (right-click it → **Extract All**). Important: actually extract it, don't just open/peek inside the zip.
2. In the unzipped folder, **double-click `Install Mirage.bat`**.
   - If Windows shows a blue "Windows protected your PC" box, click **More info**, then **Run anyway**. (That just appears because the app isn't from a big company; it's the one I sent you.)
   - A black window opens and stays open with questions, that's normal.
3. It will ask you to paste in the **relay address** and the **relay token** I gave you.
4. A window pops up showing a **Laptop ID** and a **password**. **Please send those two back to me** so I can connect. (After that you can close everything.)

> If a black window flashes and vanishes instantly, you probably ran `install.ps1` directly instead of `Install Mirage.bat`. Use the `.bat` file, it's the one that works in one click.

That's it. The app then runs quietly in the background and starts itself whenever you turn the computer on. There's no window to keep open.

## Two things to know

**The "Camera" button.** While I'm connected, I can switch the view from your screen to your **webcam**, to test that feature. Whenever the camera is on, your laptop's **camera light turns on**, so you'll always know when it's in use. It's only ever active while I'm connected and have switched to it.

**The "Blackout" button.** I also have a button that can turn **your screen solid black** for privacy, so someone walking past can't read it. I'll still see and control everything from my end. Your screen comes back to normal as soon as I switch it off or disconnect. I'm mentioning both so nothing surprises you while we're testing, that's just me, not a problem with your computer.

## When we're done testing

To remove it completely, open the folder `Mirage` inside your computer's `AppData\Local` folder and run:

```
mirage-agent.exe uninstall
```

Or just tell me and I'll walk you through it. Thanks again!
