# Runs at every logon of the test VM. The basic display driver can come up in the
# firmware's 800x600, which is too small for go-sing's window, and then has to be told
# to use the larger mode that the boot manager has already switched the screen to.
Add-Type @'
using System;
using System.Runtime.InteropServices;

public static class GoSingDisplay {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    struct DEVMODE {
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string dmDeviceName;
        public short dmSpecVersion, dmDriverVersion, dmSize, dmDriverExtra;
        public int dmFields, dmPositionX, dmPositionY, dmDisplayOrientation, dmDisplayFixedOutput;
        public short dmColor, dmDuplex, dmYResolution, dmTTOption, dmCollate;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string dmFormName;
        public short dmLogPixels;
        public int dmBitsPerPel, dmPelsWidth, dmPelsHeight, dmDisplayFlags, dmDisplayFrequency;
        public int dmICMMethod, dmICMIntent, dmMediaType, dmDitherType, dmReserved1, dmReserved2;
        public int dmPanningWidth, dmPanningHeight;
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    static extern bool EnumDisplaySettings(string device, int mode, ref DEVMODE dm);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    static extern int ChangeDisplaySettings(ref DEVMODE dm, int flags);

    public static string Set(int width, int height) {
        const int currentSettings = -1, updateRegistry = 1;
        const int pelsWidth = 0x80000, pelsHeight = 0x100000;

        DEVMODE dm = new DEVMODE();
        dm.dmSize = (short)Marshal.SizeOf(typeof(DEVMODE));
        if (EnumDisplaySettings(null, currentSettings, ref dm) && dm.dmPelsWidth >= width && dm.dmPelsHeight >= height) {
            return "ok";
        }
        dm.dmPelsWidth = width;
        dm.dmPelsHeight = height;
        dm.dmFields = pelsWidth | pelsHeight;
        int result = ChangeDisplaySettings(ref dm, updateRegistry);
        return result == 0 ? "ok" : "failed: ChangeDisplaySettings returned " + result;
    }
}
'@
Set-Content -Path 'C:\provision\display.txt' -Value ([GoSingDisplay]::Set(1024, 768))
