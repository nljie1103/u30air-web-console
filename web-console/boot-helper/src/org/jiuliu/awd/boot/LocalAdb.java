package org.jiuliu.awd.boot;

import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import java.io.ByteArrayOutputStream;
import java.io.DataInputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.math.BigInteger;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.security.KeyPairGenerator;
import java.security.KeyStore;
import java.security.PrivateKey;
import java.security.Signature;
import java.security.interfaces.RSAPublicKey;
import org.json.JSONObject;

/** A narrow local ADB transport. No caller-controlled host, port or command.
 * Never enables debug properties, installs keys, or accepts an inbound connection.
 * Android's existing adbd remains responsible for authorization.
 */
final class LocalAdb {
    private static final String ALIAS = "awd-local-adb-v1";
    private static final int CNXN = 0x4e584e43, AUTH = 0x48545541,
            OPEN = 0x4e45504f, OKAY = 0x59414b4f, WRTE = 0x45545257, CLSE = 0x45534c43;
    private static final int MAX = 64 * 1024;
    private static final byte[] SHA1_INFO = {0x30,0x21,0x30,0x09,0x06,0x05,0x2b,0x0e,0x03,0x02,0x1a,0x05,0x00,0x04,0x14};
    private static final String COMMAND = "/data/local/tmp/android-web-desktop/current -boot-action ";
    private static final String EXIT = "\nAWD_BOOT_EXIT:";
    private final DataInputStream in;
    private final OutputStream out;

    private LocalAdb(Socket socket) throws IOException {
        in = new DataInputStream(socket.getInputStream());
        out = socket.getOutputStream();
    }
    private static class Packet {
        final int command, a, b;
        final byte[] data;
        Packet(int c, int a, int b, byte[] d) { command=c;this.a=a;this.b=b;data=d; }
    }
    private static int checksum(byte[] data) {
        int sum=0; for(byte b:data)sum+=b&255; return sum;
    }
    private void send(int command,int a,int b,byte[] data) throws IOException {
        ByteBuffer h=ByteBuffer.allocate(24).order(ByteOrder.LITTLE_ENDIAN);
        h.putInt(command).putInt(a).putInt(b).putInt(data.length).putInt(checksum(data)).putInt(command ^ -1);
        out.write(h.array());out.write(data);out.flush();
    }
    private Packet receive() throws IOException {
        byte[] header=new byte[24];in.readFully(header);
        ByteBuffer h=ByteBuffer.wrap(header).order(ByteOrder.LITTLE_ENDIAN);
        int c=h.getInt(),a=h.getInt(),b=h.getInt(),size=h.getInt(),sum=h.getInt(),magic=h.getInt();
        if(magic!=(c ^ -1)||size<0||size>MAX)throw new IOException("无效的本机 ADB 数据");
        byte[] data=new byte[size];in.readFully(data);
        if(sum!=0&&sum!=checksum(data))throw new IOException("本机 ADB 校验错误");
        return new Packet(c,a,b,data);
    }
    private static byte[] text(String s) {return s.getBytes(StandardCharsets.UTF_8);}
    private static KeyStore keys(boolean create) throws Exception {
        KeyStore store=KeyStore.getInstance("AndroidKeyStore");store.load(null);
        if(!store.containsAlias(ALIAS)) {
            if(!create)throw new IOException("请先打开辅助组件完成授权");
            KeyPairGenerator g=KeyPairGenerator.getInstance("RSA","AndroidKeyStore");
            g.initialize(new KeyGenParameterSpec.Builder(ALIAS,KeyProperties.PURPOSE_SIGN)
                .setKeySize(2048).setDigests(KeyProperties.DIGEST_NONE)
                .setSignaturePaddings(KeyProperties.SIGNATURE_PADDING_RSA_PKCS1).build());
            g.generateKeyPair();
        }
        return store;
    }
    private static byte[] sign(KeyStore store,byte[] token) throws Exception {
        Signature s=Signature.getInstance("NONEwithRSA");
        s.initSign((PrivateKey)store.getKey(ALIAS,null));s.update(SHA1_INFO);s.update(token);
        return s.sign();
    }
    private static void fixedLittle(ByteBuffer buf, BigInteger n) {
        for(int i=0;i<256;i++) {buf.put(n.byteValue());n=n.shiftRight(8);}
    }
    private static byte[] publicKey(KeyStore store) throws Exception {
        RSAPublicKey key=(RSAPublicKey)store.getCertificate(ALIAS).getPublicKey();
        BigInteger n=key.getModulus(),mod=BigInteger.ONE.shiftLeft(32);
        ByteBuffer buf=ByteBuffer.allocate(524).order(ByteOrder.LITTLE_ENDIAN);
        buf.putInt(64).putInt(n.modInverse(mod).negate().intValue());
        fixedLittle(buf,n);fixedLittle(buf,BigInteger.ONE.shiftLeft(4096).mod(n));
        buf.putInt(key.getPublicExponent().intValueExact());
        return text(Base64.encodeToString(buf.array(),Base64.NO_WRAP)+" android-web-desktop@device\0");
    }
    private void connect(boolean setup) throws Exception {
        send(CNXN,0x01000000,4096,text("host::\0"));
        Packet p=receive();
        KeyStore key=null;
        if(p.command==AUTH&&p.a==1&&p.data.length==20) {
            key=keys(setup);
            send(AUTH,2,0,sign(key,p.data));p=receive();
        }
        if(p.command==AUTH&&p.a==1&&p.data.length==20&&setup) {
            // Only after explicit setup click. Android may display its normal
            // debugging confirmation dialog. The app cannot approve it.
            send(AUTH,3,0,publicKey(key));p=receive();
        }
        if(p.command!=CNXN)throw new IOException("本机 ADB 未授权或不支持此连接方式");
    }
    private JSONObject command(boolean setup) throws Exception {
        connect(setup);
        String action=setup?"probe":"run";
        send(OPEN,1,0,text("shell:"+COMMAND+action+"; printf '\\nAWD_BOOT_EXIT:%s\\n' \"$?\"\0"));
        int remote=0;
        ByteArrayOutputStream result=new ByteArrayOutputStream();
        for(int i=0;i<128;i++) {
            Packet p=receive();
            if(p.b!=1)throw new IOException("本机 ADB 通道不匹配");
            if(p.command==OKAY&&remote==0&&p.a!=0) {remote=p.a;continue;}
            if(remote==0||p.a!=remote)throw new IOException("本机 ADB 通道未建立");
            if(p.command==WRTE) {
                if(result.size()+p.data.length>16384)throw new IOException("自启返回内容过长");
                result.write(p.data);send(OKAY,1,remote,new byte[0]);
            } else if(p.command==CLSE) {
                send(CLSE,1,remote,new byte[0]);
                String output=result.toString("UTF-8").replace("\r","");
                int marker=output.lastIndexOf(EXIT);
                if(marker<0||!output.substring(marker+EXIT.length()).trim().equals("0"))
                    throw new IOException("设备服务尚未就绪或不支持开机自启");
                return new JSONObject(output.substring(0,marker).trim());
            } else throw new IOException("本机 ADB 返回异常");
        }
        throw new IOException("本机 ADB 命令未结束");
    }
    static JSONObject execute(boolean setup) throws Exception {
        try(Socket socket=new Socket()) {
            socket.connect(new InetSocketAddress("127.0.0.1",5555),3000);
            socket.setSoTimeout(setup?60000:25000);
            return new LocalAdb(socket).command(setup);
        }
    }
}
