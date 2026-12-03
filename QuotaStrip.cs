using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Drawing.Imaging;
using System.Runtime.InteropServices;
using System.Windows.Forms;

public class QuotaStrip : Control
{
    public readonly IntPtr Host;
    public string Five = "--", Weekly = "--", FiveReset = "", WeeklyReset = "";
    public bool Dates;
    public float ScaleFactor = 1;

    [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] public static extern uint GetDpiForWindow(IntPtr window);
    [DllImport("user32.dll")] public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("user32.dll")] public static extern bool GetClientRect(IntPtr h, out RectangleEdges rect);
    [DllImport("user32.dll")] static extern bool ClientToScreen(IntPtr h, ref Point point);
    [DllImport("user32.dll")] static extern IntPtr WindowFromPoint(Point p);
    [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr h, uint flags);
    [DllImport("user32.dll")] static extern bool SetLayeredWindowAttributes(IntPtr h, uint key, byte alpha, uint flags);
    [DllImport("user32.dll")] public static extern IntPtr GetParent(IntPtr h);
    [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr h);
    public static bool CaptureToolbar(IntPtr host, Bitmap target, int left, int top)
    {
        RectangleEdges bounds;
        if (!GetClientRect(host, out bounds) || bounds.Right <= 0 || bounds.Bottom <= 0) return false;
        Point origin = new Point(left, top);
        if (!ClientToScreen(host, ref origin)) return false;
        // A visible Codex window on a second monitor may not have keyboard focus.
        for (int x = 16; x < target.Width; x += Math.Max(1, (target.Width - 32) / 4))
            if (GetAncestor(WindowFromPoint(new Point(origin.X + x, origin.Y + target.Height / 2)), 2) != host)
                return false;
        try {
            using (Graphics g = Graphics.FromImage(target))
                g.CopyFromScreen(origin, Point.Empty, target.Size);
            return true;
        } catch (System.ComponentModel.Win32Exception) { return false; }
    }
    public static uint ToolbarFingerprint(Bitmap bitmap, Rectangle region, Rectangle overlay, int[] row)
    {
        BitmapData data = bitmap.LockBits(region, ImageLockMode.ReadOnly, PixelFormat.Format32bppArgb);
        try {
            uint hash = 2166136261;
            for (int y = 0; y < region.Height; y += 4) {
                Marshal.Copy(IntPtr.Add(data.Scan0, y * data.Stride), row, 0, region.Width);
                for (int x = 0; x < region.Width; x += 4) {
                    if (!overlay.Contains(region.X + x, region.Y + y))
                        hash = unchecked((hash ^ (uint)row[x]) * 16777619);
                }
            }
            return hash;
        } finally { bitmap.UnlockBits(data); }
    }
    public static bool IsToolbarAreaClear(Bitmap bitmap, Rectangle area, Rectangle overlay, Color background)
    {
        for (int x = area.Left; x < area.Right; x += 3) {
            for (int y = area.Top + 1; y < area.Bottom - 1; y += 3) {
                if (overlay.Contains(x, y)) continue;
                Color pixel = bitmap.GetPixel(x, y);
                if (Math.Abs(pixel.R - background.R) + Math.Abs(pixel.G - background.G) +
                    Math.Abs(pixel.B - background.B) > 70) return false;
            }
        }
        return true;
    }
    [DllImport("user32.dll")] static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int w, int height, uint flags);
    [DllImport("user32.dll")] static extern bool ShowWindow(IntPtr h, int command);
    public struct RectangleEdges { public int Left, Top, Right, Bottom; }

    public QuotaStrip(IntPtr host)
    {
        Host = host;
        SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer, true);
        AccessibleName = "Codex quota";
        TabStop = false;
    }
    protected override CreateParams CreateParams
    {
        get {
            CreateParams cp = base.CreateParams;
            cp.Parent = Host;
            cp.Style = 0x40000000; // WS_CHILD, initially hidden
            cp.ExStyle = 0x08080000; // WS_EX_NOACTIVATE | WS_EX_LAYERED
            return cp;
        }
    }
    public void Place(int x, int y, int width, int height)
    {
        SetLayeredWindowAttributes(Handle, 0, 255, 2);
        SetWindowPos(Handle, IntPtr.Zero, x, y, width, height, 0x50);
        Invalidate();
        Update();
    }
    public void Conceal() { if (IsHandleCreated) ShowWindow(Handle, 0); }
    protected override void WndProc(ref Message m)
    {
        if (m.Msg == 0x84) { m.Result = new IntPtr(-1); return; }
        base.WndProc(ref m);
    }
    protected override void OnPaint(PaintEventArgs e)
    {
        Graphics g = e.Graphics;
        g.Clear(BackColor);
        g.SmoothingMode = SmoothingMode.AntiAlias;
        g.ScaleTransform(ScaleFactor, ScaleFactor);
        bool dark = BackColor.GetBrightness() < .5;
        using (Font font = new Font("Segoe UI", 11, GraphicsUnit.Pixel))
        using (StringFormat format = StringFormat.GenericTypographic)
        using (Brush ink = new SolidBrush(dark ? Color.WhiteSmoke : Color.FromArgb(55, 58, 58)))
        using (Pen track = new Pen(dark ? Color.DimGray : Color.Gainsboro, 1.6f))
        using (Pen fill = new Pen(Color.FromArgb(64, 166, 113), 1.6f)) {
            format.FormatFlags |= StringFormatFlags.MeasureTrailingSpaces;
            float right = Width / ScaleFactor - 2;
            float centerY = Height / ScaleFactor / 2;
            float textY = centerY - font.GetHeight(g) / 2;
            // Lay out from the model button towards the left.
            for (int index = 1; index >= 0; index--) {
                string value = index == 0 ? Five : Weekly;
                string label = (index == 0 ? "5-hour" : "Weekly") + " \u00b7 " + value;
                if (Dates) label += " " + (index == 0 ? FiveReset : WeeklyReset);
                right -= g.MeasureString(label, font, PointF.Empty, format).Width;
                g.DrawString(label, font, ink, right, textY, format);
                right -= 12;
                g.DrawEllipse(track, right, centerY - 4, 8, 8);
                int percent;
                if (int.TryParse(value.TrimEnd('%'), out percent) && percent > 0)
                    g.DrawArc(fill, right, centerY - 4, 8, 8, -90, Math.Min(100, percent) * 3.6f);
                if (index == 1) {
                    const string separator = " -- ";
                    right -= g.MeasureString(separator, font, PointF.Empty, format).Width;
                    g.DrawString(separator, font, ink, right, textY, format);
                }
            }
        }
    }
}
