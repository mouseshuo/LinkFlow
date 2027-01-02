package io.github.mouseshuo.linkflow;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Color;
import android.graphics.ImageFormat;
import android.hardware.Camera;
import android.os.Bundle;
import android.view.Gravity;
import android.view.SurfaceHolder;
import android.view.SurfaceView;
import android.widget.FrameLayout;
import android.widget.TextView;
import android.widget.Toast;
import com.google.zxing.BinaryBitmap;
import com.google.zxing.PlanarYUVLuminanceSource;
import com.google.zxing.common.HybridBinarizer;
import com.google.zxing.qrcode.QRCodeReader;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicBoolean;

// The system camera is opened only on an explicit scan. QR data stays in
// memory. Only a well-formed one-use LinkFlow code can reach the WebView.
@SuppressWarnings("deprecation")
public final class ScanActivity extends Activity implements SurfaceHolder.Callback {
    private SurfaceHolder surface;
    private Camera camera;
    private final ExecutorService decode=Executors.newSingleThreadExecutor();
    private final AtomicBoolean working=new AtomicBoolean(false);
    private volatile boolean done;
    private boolean active;
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        FrameLayout root=new FrameLayout(this);
        root.setBackgroundColor(Color.BLACK);
        SurfaceView preview=new SurfaceView(this);
        root.addView(preview);
        TextView label=new TextView(this);
        label.setTextColor(Color.WHITE);
        label.setBackgroundColor(0x990e1531);
        label.setText("对准 LinkFlow 连接码\n轻触此处取消");
        label.setGravity(Gravity.CENTER);
        label.setTextSize(17);
        label.setPadding(30,42,30,92);
        label.setOnClickListener(v->finish());
        root.addView(label,new FrameLayout.LayoutParams(-1,-2,Gravity.BOTTOM));
        setContentView(root);
        preview.getHolder().addCallback(this);
    }
    @Override public void surfaceCreated(SurfaceHolder holder){ surface=holder;openCamera(); }
    @Override public void surfaceChanged(SurfaceHolder holder,int fmt,int w,int h){}
    @Override public void surfaceDestroyed(SurfaceHolder holder){ surface=null;releaseCamera(); }
    @Override protected void onResume(){ super.onResume(); active=true;openCamera(); }
    @Override protected void onPause(){ active=false;releaseCamera();super.onPause(); }
    @Override protected void onDestroy(){done=true;decode.shutdownNow();super.onDestroy();}
    private void releaseCamera(){
        if (camera!=null) {
            try {camera.setPreviewCallback(null);camera.stopPreview();}catch(RuntimeException ignored){}
            camera.release();camera=null;
        }
    }
    private void openCamera(){
        if (surface==null||camera!=null||!active||done)return;
        try {
            camera=Camera.open();
            Camera.Parameters params=camera.getParameters();
            params.setPreviewFormat(ImageFormat.NV21);
            Camera.Size selected=null;
            for (Camera.Size s:params.getSupportedPreviewSizes()) {
                if (selected==null || Math.abs(s.width-1280)<Math.abs(selected.width-1280)) selected=s;
            }
            if (selected!=null)params.setPreviewSize(selected.width,selected.height);
            if (params.getSupportedFocusModes().contains(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE))
                params.setFocusMode(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE);
            camera.setParameters(params);
            Camera.Size size=camera.getParameters().getPreviewSize();
            camera.setDisplayOrientation(90);
            camera.setPreviewDisplay(surface);
            camera.setPreviewCallback((frame,device)->{
                if(done || frame==null || !working.compareAndSet(false,true))return;
                byte[] y=java.util.Arrays.copyOf(frame,size.width*size.height);
                decode.execute(()->read(y,size.width,size.height));
            });
            camera.startPreview();
        } catch (Exception ex) {
            releaseCamera();
            Toast.makeText(this,"相机不可用，请粘贴连接码。",Toast.LENGTH_LONG).show();
            finish();
        }
    }
    private void read(byte[] bytes,int width,int height) {
        try {
            PlanarYUVLuminanceSource source=new PlanarYUVLuminanceSource(bytes,width,height,0,0,width,height,false);
            String code=new QRCodeReader().decode(new BinaryBitmap(new HybridBinarizer(source))).getText();
            if(!done && code.matches("(?:lfc1\\.[a-zA-Z0-9_-]{72}|lfc2\\.[a-zA-Z0-9_-]{96,295})")){
                done=true;
                runOnUiThread(()->{setResult(RESULT_OK,new Intent().putExtra("code",code));finish();});
            }
        } catch(Exception ignored) {
            // Keep scanning when no code is visible.
        } finally {working.set(false);}
    }
}
