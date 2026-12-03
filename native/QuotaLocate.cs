using System;
using System.Drawing;
using System.Drawing.Imaging;
using System.Globalization;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;
using System.Threading;
using Windows.Globalization;
using Windows.Graphics.Imaging;
using Windows.Media.Ocr;
using Windows.Storage.Streams;

internal static class QuotaLocate
{
    private static readonly Regex ModelLine = new Regex(@"GPT\s*[-\u2013.]?\s*\d", RegexOptions.IgnoreCase);
    private static readonly Regex ModelWord = new Regex(@"^GPT(?:[-\u2013.]?\d|$)", RegexOptions.IgnoreCase);

    [MTAThread]
    private static int Main(string[] args)
    {
        long handle;
        if (args.Length != 1 || !long.TryParse(args[0], NumberStyles.None, CultureInfo.InvariantCulture, out handle) ||
            handle <= 0) return 2;
        try {
            Locate(new IntPtr(handle));
            return 0;
        } catch (Exception error) {
            Console.Error.WriteLine(error.Message);
            return 1;
        }
    }

    private static void Locate(IntPtr host)
    {
        QuotaStrip.SetThreadDpiAwarenessContext(new IntPtr(-4));
        QuotaStrip.RectangleEdges client;
        uint dpi = QuotaStrip.GetDpiForWindow(host);
        if (dpi == 0 || !QuotaStrip.GetClientRect(host, out client)) return;
        double scale = dpi / 96.0;
        int width = Math.Min(client.Right, (int)OcrEngine.MaxImageDimension);
        int height = Math.Min(client.Bottom, Convert.ToInt32(135 * scale));
        if (width < 80 || height < 10) return;
        int left = Convert.ToInt32((client.Right - width) / 2.0);
        int top = client.Bottom - height;

        using (Bitmap frame = new Bitmap(width, height, PixelFormat.Format32bppArgb)) {
            if (!QuotaStrip.CaptureToolbar(host, frame, left, top)) return;
            RectangleF anchor = ReadAnchor(frame);
            if (anchor.IsEmpty) return;
            int center = Convert.ToInt32(anchor.Y + anchor.Height / 2);
            int y = Convert.ToInt32(center - 10 * scale);
            int stripHeight = Convert.ToInt32(20 * scale);
            if (y < 0 || y + stripHeight >= height) return;
            foreach (int gap in new[] { 9, 24 }) {
                int right = Convert.ToInt32(anchor.X - gap * scale);
                if (right < 1) continue;
                Color background = frame.GetPixel(right, center);
                foreach (int logicalWidth in new[] { 340, 184 }) {
                    int stripWidth = Convert.ToInt32(logicalWidth * scale);
                    int x = right - stripWidth;
                    if (x < 0) continue;
                    Rectangle area = new Rectangle(x, y, stripWidth, stripHeight);
                    if (!QuotaStrip.IsToolbarAreaClear(frame, area, Rectangle.Empty, background)) continue;
                    int color = background.R | (background.G << 8) | (background.B << 16);
                    Console.WriteLine(string.Format(CultureInfo.InvariantCulture,
                        "{{\"X\":{0},\"Y\":{1},\"Width\":{2},\"Height\":{3},\"Dates\":{4},\"Background\":{5}," +
                        "\"AnchorX\":{6},\"AnchorY\":{7},\"AnchorWidth\":{8},\"AnchorHeight\":{9}}}",
                        left + x, top + y, stripWidth, stripHeight, logicalWidth == 340 ? "true" : "false", color,
                        left + (int)Math.Floor(anchor.X), top + (int)Math.Floor(anchor.Y),
                        (int)Math.Ceiling(anchor.Width), (int)Math.Ceiling(anchor.Height)));
                    return;
                }
            }
        }
    }

    private static RectangleF ReadAnchor(Bitmap frame)
    {
        OcrEngine engine = OcrEngine.TryCreateFromLanguage(new Language("en-US")) ??
            OcrEngine.TryCreateFromUserProfileLanguages();
        if (engine == null) throw new InvalidOperationException("Windows OCR language unavailable.");
        byte[] pixels = new byte[checked(frame.Width * frame.Height * 4)];
        BitmapData data = frame.LockBits(new Rectangle(0, 0, frame.Width, frame.Height),
            ImageLockMode.ReadOnly, PixelFormat.Format32bppArgb);
        try {
            int rowSize = frame.Width * 4;
            for (int y = 0; y < frame.Height; y++)
                Marshal.Copy(IntPtr.Add(data.Scan0, y * data.Stride), pixels, y * rowSize, rowSize);
        } finally {
            frame.UnlockBits(data);
        }
        RectangleF anchor = RectangleF.Empty;
        using (DataWriter writer = new DataWriter()) {
            writer.WriteBytes(pixels);
            using (SoftwareBitmap bitmap = SoftwareBitmap.CreateCopyFromBuffer(writer.DetachBuffer(),
                BitmapPixelFormat.Bgra8, frame.Width, frame.Height, BitmapAlphaMode.Ignore))
            using (ManualResetEventSlim completed = new ManualResetEventSlim()) {
                var operation = engine.RecognizeAsync(bitmap);
                operation.Completed = (sender, status) => completed.Set();
                completed.Wait();
                OcrResult result = operation.GetResults();
                foreach (OcrLine line in result.Lines) {
                    if (!ModelLine.IsMatch(line.Text)) continue;
                    foreach (OcrWord word in line.Words) {
                        if (!ModelWord.IsMatch(word.Text)) continue;
                        Windows.Foundation.Rect bounds = word.BoundingRect;
                        if (anchor.IsEmpty || bounds.Y > anchor.Y)
                            anchor = new RectangleF((float)bounds.X, (float)bounds.Y, (float)bounds.Width, (float)bounds.Height);
                    }
                }
            }
        }
        return anchor;
    }
}
