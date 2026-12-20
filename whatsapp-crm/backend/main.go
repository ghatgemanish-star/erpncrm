package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	_ "github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

type App struct {
	db *sql.DB
	jwtKey []byte
	waMu sync.RWMutex
	wa *whatsmeow.Client
	qr string
	waState string
	waErr string
	aiAuto bool
}
type User struct { ID int64 `json:"id"`; Name string `json:"name"`; Email string `json:"email"`; Role string `json:"role"`; Branch string `json:"branch"` }
type claims struct { UserID int64 `json:"uid"`; Role string `json:"role"`; jwt.RegisteredClaims }
type ctxKey string
const userKey ctxKey = "user"

func main() {
	dsn:=env("DATABASE_URL","postgres://erp:change-me@db:5432/erpncrm?sslmode=disable")
	db,err:=sql.Open("postgres",dsn); if err!=nil { log.Fatal(err) }; defer db.Close()
	db.SetMaxOpenConns(20); db.SetMaxIdleConns(5); db.SetConnMaxLifetime(30*time.Minute)
	ctx:=context.Background()
	for i:=0;i<30;i++ { if err=db.PingContext(ctx); err==nil { break }; log.Printf("waiting for PostgreSQL: %v",err); time.Sleep(2*time.Second) }
	if err!=nil { log.Fatal(err) }
	schema,err:=os.ReadFile("schema.sql"); if err!=nil { log.Fatal(err) }
	if _,err=db.Exec(string(schema)); err!=nil { log.Fatalf("migrate schema: %v",err) }
	a:=&App{db:db,jwtKey:[]byte(os.Getenv("JWT_SECRET")),waState:"disconnected"}
	if len(a.jwtKey)<32 { log.Fatal("JWT_SECRET must contain at least 32 characters") }
	if err=a.bootstrapAdmin(); err!=nil { log.Fatal(err) }
	a.loadWhatsApp()
	go a.startFollowupWorker()
	mux:=http.NewServeMux()
	mux.HandleFunc("GET /health",func(w http.ResponseWriter,r *http.Request){writeJSON(w,200,map[string]any{"ok":true,"service":"erpncrm-whatsapp-v2","whatsapp":a.whatsappStatus()})})
	mux.HandleFunc("POST /api/auth/login",a.login)
	mux.Handle("GET /api/auth/me",a.auth(http.HandlerFunc(a.me)))
	mux.Handle("POST /api/auth/users",a.auth(a.requireRole("admin")(http.HandlerFunc(a.createUser))))
	mux.Handle("GET /api/dashboard",a.auth(http.HandlerFunc(a.dashboard)))
	mux.Handle("GET /api/leads",a.auth(http.HandlerFunc(a.listLeads)))
	mux.Handle("POST /api/leads",a.auth(a.requireRole("admin","manager","sales")(http.HandlerFunc(a.createLead))))
	mux.Handle("PATCH /api/leads/{id}",a.auth(a.requireRole("admin","manager","sales")(http.HandlerFunc(a.updateLead))))
	mux.Handle("GET /api/conversations",a.auth(http.HandlerFunc(a.conversations)))
	mux.Handle("GET /api/conversations/{phone}/messages",a.auth(http.HandlerFunc(a.messages)))
	mux.Handle("POST /api/messages/send",a.auth(a.requireRole("admin","manager","sales")(http.HandlerFunc(a.sendMessage))))
	mux.Handle("GET /api/whatsapp/status",a.auth(http.HandlerFunc(a.waStatus)))
	mux.Handle("GET /api/whatsapp/qr",a.auth(http.HandlerFunc(a.waQR)))
	mux.Handle("POST /api/whatsapp/connect",a.auth(a.requireRole("admin")(http.HandlerFunc(a.connectWhatsApp))))
	mux.Handle("POST /api/whatsapp/disconnect",a.auth(a.requireRole("admin")(http.HandlerFunc(a.disconnectWhatsApp))))
	mux.Handle("GET /api/settings",a.auth(http.HandlerFunc(a.getSettings)))
	mux.Handle("PATCH /api/settings/ai",a.auth(a.requireRole("admin")(http.HandlerFunc(a.setAI))))
	mux.Handle("POST /api/ai/draft",a.auth(http.HandlerFunc(a.aiDraft)))
	mux.Handle("POST /api/orders",a.auth(a.requireRole("admin","manager","sales")(http.HandlerFunc(a.createOrder))))
	mux.Handle("GET /api/orders",a.auth(http.HandlerFunc(a.listOrders)))
	mux.Handle("/",http.FileServer(http.Dir("./web")))
	addr:=env("ADDR",":8080")
	log.Printf("ERPnCRM WhatsApp V2 listening on %s",addr)
	log.Fatal(http.ListenAndServe(addr,securityHeaders(mux)))
}

func env(k,d string) string { if v:=os.Getenv(k); v!="" { return v }; return d }
func writeJSON(w http.ResponseWriter,status int,v any) { w.Header().Set("Content-Type","application/json"); w.WriteHeader(status); _=json.NewEncoder(w).Encode(v) }
func readJSON(r *http.Request,v any) error { defer r.Body.Close(); dec:=json.NewDecoder(http.MaxBytesReader(nil,r.Body,1<<20)); dec.DisallowUnknownFields(); return dec.Decode(v) }
func (a *App) audit(u User,action,entity,id string) { _,_=a.db.Exec("INSERT INTO audit_logs(user_id,action,entity,entity_id) VALUES($1,$2,$3,$4)",u.ID,action,entity,id) }
func (a *App) bootstrapAdmin() error {
	email:=strings.ToLower(strings.TrimSpace(env("BOOTSTRAP_EMAIL","admin@example.com")))
	pass:=env("BOOTSTRAP_PASSWORD","")
	if pass=="" { return errors.New("BOOTSTRAP_PASSWORD is required; set a strong initial admin password") }
	var n int; if err:=a.db.QueryRow("SELECT count(*) FROM users").Scan(&n); err!=nil{return err}; if n>0{return nil}
	hash,err:=bcrypt.GenerateFromPassword([]byte(pass),bcrypt.DefaultCost); if err!=nil{return err}
	_,err=a.db.Exec("INSERT INTO users(name,email,password_hash,role,branch) VALUES($1,$2,$3,'admin','Head Office')","ERP Administrator",email,string(hash))
	return err
}
func (a *App) login(w http.ResponseWriter,r *http.Request) {
	var in struct{Email string `json:"email"`;Password string `json:"password"`}
	if readJSON(r,&in)!=nil { http.Error(w,"Invalid request",400); return }
	var u User; var hash string
	err:=a.db.QueryRow("SELECT id,name,email,role,branch,password_hash FROM users WHERE lower(email)=lower($1) AND active=true",in.Email).Scan(&u.ID,&u.Name,&u.Email,&u.Role,&u.Branch,&hash)
	if err!=nil || bcrypt.CompareHashAndPassword([]byte(hash),[]byte(in.Password))!=nil { http.Error(w,"Invalid email or password",401); return }
	t:=jwt.NewWithClaims(jwt.SigningMethodHS256,claims{u.ID,u.Role,jwt.RegisteredClaims{ExpiresAt:jwt.NewNumericDate(time.Now().Add(12*time.Hour)),IssuedAt:jwt.NewNumericDate(time.Now())}})
	token,err:=t.SignedString(a.jwtKey); if err!=nil { http.Error(w,"Could not create session",500); return }
	writeJSON(w,200,map[string]any{"token":token,"user":u})
}
func (a *App) auth(next http.Handler) http.Handler { return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
	h:=strings.TrimPrefix(r.Header.Get("Authorization"),"Bearer "); if h=="" { http.Error(w,"Sign in required",401);return }
	t,err:=jwt.ParseWithClaims(h,&claims{},func(t *jwt.Token)(any,error){if t.Method!=jwt.SigningMethodHS256{return nil,fmt.Errorf("invalid signing method")};return a.jwtKey,nil})
	if err!=nil || !t.Valid {http.Error(w,"Session expired",401);return}
	c:=t.Claims.(*claims); var u User
	if err=a.db.QueryRow("SELECT id,name,email,role,branch FROM users WHERE id=$1 AND active=true",c.UserID).Scan(&u.ID,&u.Name,&u.Email,&u.Role,&u.Branch);err!=nil{http.Error(w,"User unavailable",401);return}
	next.ServeHTTP(w,r.WithContext(context.WithValue(r.Context(),userKey,u)))
})}
func current(r *http.Request) User { u,_:=r.Context().Value(userKey).(User);return u }
func (a *App) requireRole(roles ...string) func(http.Handler) http.Handler { return func(next http.Handler)http.Handler{return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){u:=current(r);for _,x:=range roles{if u.Role==x{next.ServeHTTP(w,r);return}};http.Error(w,"Insufficient role",403)})}} }
func (a *App) me(w http.ResponseWriter,r *http.Request){writeJSON(w,200,current(r))}
func (a *App) createUser(w http.ResponseWriter,r *http.Request){
	var in struct{Name,Email,Password,Role,Branch string}; if readJSON(r,&in)!=nil || len(in.Password)<12 || in.Email=="" {http.Error(w,"Provide email and password of at least 12 characters",400);return}
	if in.Role!="admin"&&in.Role!="manager"&&in.Role!="sales"&&in.Role!="viewer"{http.Error(w,"Invalid role",400);return}
	h,_:=bcrypt.GenerateFromPassword([]byte(in.Password),bcrypt.DefaultCost)
	var id int64;err:=a.db.QueryRow("INSERT INTO users(name,email,password_hash,role,branch) VALUES($1,$2,$3,$4,$5) RETURNING id",in.Name,strings.ToLower(in.Email),string(h),in.Role,defaultString(in.Branch,"Head Office")).Scan(&id)
	if err!=nil{http.Error(w,"Could not create user (email may already exist)",409);return};a.audit(current(r),"create","user",strconv.FormatInt(id,10));writeJSON(w,201,map[string]any{"id":id})
}
func defaultString(s,d string)string{if strings.TrimSpace(s)==""{return d};return s}
func (a *App) dashboard(w http.ResponseWriter,r *http.Request){
	var leads,open,due int;var pipeline,revenue float64
	_ = a.db.QueryRow("SELECT count(*),count(*) FILTER(WHERE status NOT IN ('Won','Lost')),COALESCE(sum(deal_value) FILTER(WHERE status NOT IN ('Won','Lost')),0),count(*) FILTER(WHERE follow_up_at<=NOW() AND status NOT IN ('Won','Lost')) FROM leads").Scan(&leads,&open,&pipeline,&due)
	_ = a.db.QueryRow("SELECT COALESCE(sum(amount),0) FROM orders WHERE status='Paid'").Scan(&revenue)
	var conv,unread int;_ = a.db.QueryRow("SELECT count(*) FROM conversations").Scan(&conv);_ = a.db.QueryRow("SELECT COALESCE(sum(unread_count),0) FROM conversations").Scan(&unread)
	writeJSON(w,200,map[string]any{"leads":leads,"open_opportunities":open,"pipeline_value":pipeline,"followups_due":due,"attributed_revenue":revenue,"conversations":conv,"unread":unread,"whatsapp":a.whatsappStatus()})
}
func (a *App) listLeads(w http.ResponseWriter,r *http.Request){
	rows,err:=a.db.Query(`SELECT l.id,l.name,l.phone,l.product,l.source,l.status,l.deal_value,l.branch,COALESCE(u.name,''),l.notes,l.follow_up_at,l.whatsapp_opt_in,l.opted_out,l.created_at FROM leads l LEFT JOIN users u ON u.id=l.owner_id ORDER BY l.created_at DESC LIMIT 500`)
	if err!=nil{http.Error(w,"Database error",500);return};defer rows.Close();out:=[]map[string]any{}
	for rows.Next(){var id int64;var name,phone,product,source,status,branch,owner,notes string;var value float64;var follow,created sql.NullTime;var opt,outFlag bool
		if rows.Scan(&id,&name,&phone,&product,&source,&status,&value,&branch,&owner,&notes,&follow,&opt,&outFlag,&created)==nil{out=append(out,map[string]any{"id":id,"name":name,"phone":phone,"product":product,"source":source,"status":status,"deal_value":value,"branch":branch,"owner":owner,"notes":notes,"follow_up_at":follow.Time,"whatsapp_opt_in":opt,"opted_out":outFlag,"created_at":created.Time})}}
	writeJSON(w,200,out)
}
func (a *App) createLead(w http.ResponseWriter,r *http.Request){
	var x struct{Name,Phone,Product,Source,Status,Branch,Notes string;DealValue float64 `json:"deal_value"`;FollowUp string `json:"follow_up_at"`;WhatsAppOptIn bool `json:"whatsapp_opt_in"`}
	if readJSON(r,&x)!=nil||strings.TrimSpace(x.Name)==""||strings.TrimSpace(x.Phone)==""{http.Error(w,"Name and phone are required",400);return}
	var follow any;if x.FollowUp!=""{t,e:=time.Parse(time.RFC3339,x.FollowUp);if e!=nil{t,e=time.Parse("2006-01-02",x.FollowUp)};if e!=nil{http.Error(w,"Invalid follow-up date",400);return};follow=t}
	u:=current(r);var id int64
	err:=a.db.QueryRow(`INSERT INTO leads(name,phone,product,source,status,deal_value,branch,owner_id,notes,follow_up_at,whatsapp_opt_in) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`,x.Name,normalizePhone(x.Phone),x.Product,defaultString(x.Source,"WhatsApp"),defaultString(x.Status,"New"),x.DealValue,defaultString(x.Branch,u.Branch),u.ID,x.Notes,follow,x.WhatsAppOptIn).Scan(&id)
	if err!=nil{http.Error(w,"Could not save lead",500);return};a.audit(u,"create","lead",strconv.FormatInt(id,10));writeJSON(w,201,map[string]any{"id":id})
}
func (a *App) updateLead(w http.ResponseWriter,r *http.Request){
	id:=r.PathValue("id");var x struct{Status *string `json:"status"`;DealValue *float64 `json:"deal_value"`;OwnerID *int64 `json:"owner_id"`;Notes *string `json:"notes"`;WhatsAppOptIn *bool `json:"whatsapp_opt_in"`;OptedOut *bool `json:"opted_out"`}
	if readJSON(r,&x)!=nil{http.Error(w,"Invalid request",400);return}
	res,err:=a.db.Exec(`UPDATE leads SET status=COALESCE($1,status),deal_value=COALESCE($2,deal_value),owner_id=COALESCE($3,owner_id),notes=COALESCE($4,notes),whatsapp_opt_in=COALESCE($5,whatsapp_opt_in),opted_out=COALESCE($6,opted_out),updated_at=NOW() WHERE id=$7`,x.Status,x.DealValue,x.OwnerID,x.Notes,x.WhatsAppOptIn,x.OptedOut,id)
	if err!=nil{http.Error(w,"Update failed",500);return};n,_:=res.RowsAffected();if n==0{http.Error(w,"Lead not found",404);return};a.audit(current(r),"update","lead",id);writeJSON(w,200,map[string]bool{"ok":true})
}
func normalizePhone(s string)string{v:=strings.TrimSpace(s);v=strings.ReplaceAll(v," ","");v=strings.ReplaceAll(v,"-","");v=strings.ReplaceAll(v,"(","");v=strings.ReplaceAll(v,")","");return strings.TrimPrefix(v,"+")}
func (a *App) conversations(w http.ResponseWriter,r *http.Request){
	rows,err:=a.db.Query("SELECT phone,customer_name,last_message_at,unread_count,COALESCE((SELECT body FROM messages m JOIN conversations c2 ON c2.id=m.conversation_id WHERE c2.id=c.id ORDER BY m.created_at DESC LIMIT 1),''),opted_out FROM conversations c ORDER BY last_message_at DESC NULLS LAST LIMIT 200")
	if err!=nil{http.Error(w,"Database error",500);return};defer rows.Close();out:=[]any{}
	for rows.Next(){var p,n,b string;var t sql.NullTime;var u int;var o bool;if rows.Scan(&p,&n,&t,&u,&b,&o)==nil{out=append(out,map[string]any{"phone":p,"name":n,"last_message_at":t.Time,"unread":u,"last_message":b,"opted_out":o})}}
	writeJSON(w,200,out)
}
func (a *App) messages(w http.ResponseWriter,r *http.Request){
	phone:=normalizePhone(r.PathValue("phone"));rows,err:=a.db.Query(`SELECT m.direction,m.body,m.status,m.created_at,COALESCE(u.name,'') FROM messages m JOIN conversations c ON c.id=m.conversation_id LEFT JOIN users u ON u.id=m.sent_by WHERE c.phone=$1 ORDER BY m.created_at ASC LIMIT 300`,phone)
	if err!=nil{http.Error(w,"Database error",500);return};defer rows.Close();out:=[]any{}
	for rows.Next(){var d,b,s,u string;var t time.Time;if rows.Scan(&d,&b,&s,&t,&u)==nil{out=append(out,map[string]any{"direction":d,"body":b,"status":s,"created_at":t,"sent_by":u})}}
	_,_=a.db.Exec("UPDATE conversations SET unread_count=0 WHERE phone=$1",phone);writeJSON(w,200,out)
}
func (a *App) sendMessage(w http.ResponseWriter,r *http.Request){
	var x struct{Phone string `json:"phone"`;Body string `json:"body"`};if readJSON(r,&x)!=nil||x.Phone==""||strings.TrimSpace(x.Body)==""{http.Error(w,"Phone and message required",400);return}
	phone:=normalizePhone(x.Phone);var opt,out bool;var last sql.NullTime
	err:=a.db.QueryRow("SELECT whatsapp_opt_in,opted_out,(SELECT last_inbound_at FROM conversations WHERE phone=$1) FROM leads WHERE phone=$1 ORDER BY created_at DESC LIMIT 1",phone).Scan(&opt,&out,&last)
	if err!=nil && err!=sql.ErrNoRows{http.Error(w,"Could not verify consent",500);return}
	var convOut bool;_ = a.db.QueryRow("SELECT opted_out,last_inbound_at FROM conversations WHERE phone=$1",phone).Scan(&convOut,&last);out=out||convOut
	if out{http.Error(w,"Customer opted out. Sending is blocked.",403);return}
	if !opt && (!last.Valid||time.Since(last.Time)>24*time.Hour){http.Error(w,"Record customer WhatsApp opt-in before proactive messages; a recent inbound message also permits a contextual reply.",403);return}
	a.waMu.RLock();client:=a.wa;a.waMu.RUnlock();if client==nil||!client.IsConnected(){http.Error(w,"WhatsApp is not connected",503);return}
	jid,err:=types.ParseJID(phone+"@s.whatsapp.net");if err!=nil{http.Error(w,"Invalid WhatsApp number",400);return}
	_,err=client.SendMessage(r.Context(),jid,&waE2E.Message{Conversation:proto.String(x.Body)});if err!=nil{http.Error(w,"WhatsApp send failed: "+err.Error(),502);return}
	_,_=a.db.Exec(`INSERT INTO conversations(phone,customer_name,last_message_at) VALUES($1,$1,NOW()) ON CONFLICT(phone) DO UPDATE SET last_message_at=NOW()`,phone)
	_,_=a.db.Exec(`INSERT INTO messages(conversation_id,direction,body,status,sent_by) SELECT id,'out',$2,'sent',$3 FROM conversations WHERE phone=$1`,phone,x.Body,current(r).ID)
	a.audit(current(r),"send_message","conversation",phone);writeJSON(w,200,map[string]bool{"sent":true})
}
func (a *App) createOrder(w http.ResponseWriter,r *http.Request){
	var x struct{LeadID int64 `json:"lead_id"`;Phone string `json:"customer_phone"`;Ref string `json:"order_ref"`;Amount float64 `json:"amount"`;Source string `json:"source"`;CampaignID int64 `json:"campaign_id"`;Branch string `json:"branch"`}
	if readJSON(r,&x)!=nil||x.Ref==""||x.Amount<=0{http.Error(w,"Order reference and positive amount required",400);return}
	u:=current(r);var id int64
	source:=x.Source; branch:=x.Branch; phone:=normalizePhone(x.Phone)
	if x.LeadID>0 { var leadSource,leadBranch,leadPhone string; if e:=a.db.QueryRow("SELECT source,branch,phone FROM leads WHERE id=$1",x.LeadID).Scan(&leadSource,&leadBranch,&leadPhone); e!=nil {http.Error(w,"Linked lead not found",404);return}; if source=="" {source=leadSource}; if branch=="" {branch=leadBranch}; if phone=="" {phone=leadPhone} }
	err:=a.db.QueryRow(`INSERT INTO orders(lead_id,customer_phone,order_ref,amount,source,campaign_id,branch,created_by) VALUES(NULLIF($1,0),$2,$3,$4,$5,NULLIF($6,0),$7,$8) RETURNING id`,x.LeadID,phone,x.Ref,x.Amount,defaultString(source,"CRM"),x.CampaignID,defaultString(branch,u.Branch),u.ID).Scan(&id)
	if err!=nil{http.Error(w,"Could not save order (reference may exist)",409);return}
	if x.LeadID>0{_,_=a.db.Exec("UPDATE leads SET status='Won',updated_at=NOW() WHERE id=$1",x.LeadID)}
	a.audit(u,"create","order",strconv.FormatInt(id,10));writeJSON(w,201,map[string]any{"id":id,"attributed":true})
}
func (a *App) listOrders(w http.ResponseWriter,r *http.Request){
	rows,err:=a.db.Query("SELECT id,order_ref,customer_phone,amount,source,branch,status,paid_at,COALESCE(lead_id,0) FROM orders ORDER BY paid_at DESC LIMIT 500");if err!=nil{http.Error(w,"Database error",500);return};defer rows.Close();out:=[]any{}
	for rows.Next(){var id,lead int64;var ref,p,s,b,st string;var amount float64;var at time.Time;if rows.Scan(&id,&ref,&p,&amount,&s,&b,&st,&at,&lead)==nil{out=append(out,map[string]any{"id":id,"order_ref":ref,"customer_phone":p,"amount":amount,"source":s,"branch":b,"status":st,"paid_at":at,"lead_id":lead})}}
	writeJSON(w,200,out)
}
func (a *App) getSettings(w http.ResponseWriter,r *http.Request){var v string;_ = a.db.QueryRow("SELECT value FROM app_settings WHERE key='ai_auto_reply'").Scan(&v);writeJSON(w,200,map[string]any{"ai_auto_reply":v=="true","ai_configured":os.Getenv("AI_API_KEY")!="","whatsapp":a.whatsappStatus()})}
func (a *App) setAI(w http.ResponseWriter,r *http.Request){var x struct{Enabled bool `json:"enabled"`};if readJSON(r,&x)!=nil{http.Error(w,"Invalid request",400);return};v:="false";if x.Enabled{v="true"};_,err:=a.db.Exec("UPDATE app_settings SET value=$1,updated_at=NOW() WHERE key='ai_auto_reply'",v);if err!=nil{http.Error(w,"Save failed",500);return};a.audit(current(r),"update","setting","ai_auto_reply");writeJSON(w,200,map[string]bool{"enabled":x.Enabled})}
func (a *App) aiDraft(w http.ResponseWriter,r *http.Request){var x struct{Phone string `json:"phone"`;Message string `json:"message"`};if readJSON(r,&x)!=nil||x.Message==""{http.Error(w,"Message required",400);return};reply,err:=a.aiReply(r.Context(),x.Message);if err!=nil{http.Error(w,err.Error(),503);return};writeJSON(w,200,map[string]string{"reply":reply})}
func (a *App) aiReply(ctx context.Context,message string)(string,error){
	key:=os.Getenv("AI_API_KEY");if key==""{return "",errors.New("AI_API_KEY is not configured")}
	base:=strings.TrimRight(env("AI_BASE_URL","https://api.openai.com/v1"),"/")
	payload:=map[string]any{"model":env("AI_MODEL","gpt-4o-mini"),"temperature":0.4,"messages":[]any{map[string]string{"role":"system","content":"You are the sales assistant for a small Indian products-and-services business. Reply politely and concisely in the customer's language. Ask one useful qualifying question when needed. Never invent prices, stock, delivery dates, discounts, guarantees or policies. If uncertain, say a human salesperson will confirm. Do not pressure customers."},map[string]string{"role":"user","content":message}}}
	b,_:=json.Marshal(payload);req,_:=http.NewRequestWithContext(ctx,"POST",base+"/chat/completions",strings.NewReader(string(b)));req.Header.Set("Authorization","Bearer "+key);req.Header.Set("Content-Type","application/json")
	resp,err:=http.DefaultClient.Do(req);if err!=nil{return "",err};defer resp.Body.Close();if resp.StatusCode/100!=2{return "",fmt.Errorf("AI provider returned %s",resp.Status)}
	var out struct{Choices []struct{Message struct{Content string `json:"content"`} `json:"message"`} `json:"choices"`};if json.NewDecoder(resp.Body).Decode(&out)!=nil||len(out.Choices)==0{return "",errors.New("AI provider returned no reply")};return strings.TrimSpace(out.Choices[0].Message.Content),nil
}
func (a *App) loadWhatsApp(){
	logger:=waLog.Stdout("WhatsApp","INFO",true);ctx:=context.Background()
	container,err:=sqlstore.New(ctx,"postgres",env("WHATSAPP_DATABASE_URL",env("DATABASE_URL","")),logger);if err!=nil{log.Printf("WhatsApp store unavailable: %v",err);return}
	device,err:=container.GetFirstDevice(ctx);if err!=nil{log.Printf("WhatsApp device store: %v",err);return}
	client:=whatsmeow.NewClient(device,logger);client.EnableAutoReconnect=true
	client.AddEventHandler(func(evt any){switch v:=evt.(type){
	case *events.QR: if len(v.Codes)>0{a.waMu.Lock();a.qr=v.Codes[0];a.waState="pairing";a.waMu.Unlock()}
	case *events.PairSuccess: a.waMu.Lock();a.qr="";a.waState="paired";a.waMu.Unlock()
	case *events.Connected: a.waMu.Lock();a.qr="";a.waState="connected";a.waErr="";a.waMu.Unlock()
	case *events.Disconnected: a.waMu.Lock();a.waState="disconnected";a.waMu.Unlock()
	case *events.Message: if !v.Info.IsFromMe {go a.handleInbound(v)}
	}})
	a.waMu.Lock();a.wa=client;a.waMu.Unlock()
	if device.ID!=nil {go func(){if e:=client.Connect();e!=nil{log.Printf("WhatsApp reconnect: %v",e)}}()}
}
func (a *App) handleInbound(v *events.Message){
	phone:=strings.TrimSuffix(v.Info.Chat.String(),"@s.whatsapp.net");if strings.Contains(phone,"@"){return}
	body:=v.Message.GetConversation();if body==""&&v.Message.GetExtendedTextMessage()!=nil{body=v.Message.GetExtendedTextMessage().GetText()};if body==""{return}
	name:=phone;_,_=a.db.Exec(`INSERT INTO conversations(phone,customer_name,last_message_at,last_inbound_at,unread_count) VALUES($1,$2,NOW(),NOW(),1) ON CONFLICT(phone) DO UPDATE SET last_message_at=NOW(),last_inbound_at=NOW(),unread_count=conversations.unread_count+1`,phone,name)
	_,_=a.db.Exec(`INSERT INTO messages(conversation_id,external_id,direction,body,status) SELECT id,$2,'in',$3,'received' FROM conversations WHERE phone=$1 ON CONFLICT(external_id) DO NOTHING`,phone,v.Info.ID,body)
	_,_=a.db.Exec(`INSERT INTO leads(name,phone,source,status) SELECT $1,$2,'WhatsApp','New' WHERE NOT EXISTS (SELECT 1 FROM leads WHERE phone=$2 AND status NOT IN ('Won','Lost'))`,name,phone)
	var optedOut bool;_ = a.db.QueryRow("SELECT opted_out FROM conversations WHERE phone=$1",phone).Scan(&optedOut)
	var enabled string;_ = a.db.QueryRow("SELECT value FROM app_settings WHERE key='ai_auto_reply'").Scan(&enabled)
	if optedOut||strings.EqualFold(strings.TrimSpace(body),"STOP")||strings.EqualFold(strings.TrimSpace(body),"UNSUBSCRIBE"){_,_=a.db.Exec("UPDATE conversations SET opted_out=true WHERE phone=$1",phone);_,_=a.db.Exec("UPDATE leads SET opted_out=true WHERE phone=$1",phone);return}
	if enabled!="true"||os.Getenv("AI_API_KEY")==""{return}
	ctx,cancel:=context.WithTimeout(context.Background(),20*time.Second);defer cancel();reply,err:=a.aiReply(ctx,body);if err!=nil{log.Printf("AI reply: %v",err);return}
	a.waMu.RLock();client:=a.wa;a.waMu.RUnlock();if client==nil{return}
	jid,e:=types.ParseJID(phone+"@s.whatsapp.net");if e!=nil{return};if _,e=client.SendMessage(ctx,jid,&waE2E.Message{Conversation:proto.String(reply)});e!=nil{log.Printf("AI WhatsApp send: %v",e);return}
	_,_=a.db.Exec(`INSERT INTO messages(conversation_id,direction,body,status) SELECT id,'out',$2,'sent' FROM conversations WHERE phone=$1`,phone,reply)
}
func (a *App) connectWhatsApp(w http.ResponseWriter,r *http.Request){
	a.waMu.Lock();defer a.waMu.Unlock();if a.wa==nil{http.Error(w,"WhatsApp session store could not be initialized; check database logs",503);return};if a.wa.IsConnected(){writeJSON(w,200,map[string]string{"state":"connected"});return}
	a.qr="";a.waState="connecting";go func(){if err:=a.wa.Connect();err!=nil{a.waMu.Lock();a.waState="error";a.waErr=err.Error();a.waMu.Unlock();log.Printf("WhatsApp connect: %v",err)}}()
	writeJSON(w,202,map[string]string{"state":"connecting","message":"Open the QR panel and scan with WhatsApp > Linked devices."})
}
func (a *App) disconnectWhatsApp(w http.ResponseWriter,r *http.Request){a.waMu.RLock();c:=a.wa;a.waMu.RUnlock();if c!=nil{c.Disconnect()};a.waMu.Lock();a.qr="";a.waState="disconnected";a.waMu.Unlock();writeJSON(w,200,map[string]string{"state":"disconnected"})}
func (a *App) whatsappStatus()map[string]any{a.waMu.RLock();defer a.waMu.RUnlock();connected:=a.wa!=nil&&a.wa.IsConnected();state:=a.waState;if connected{state="connected"};return map[string]any{"state":state,"connected":connected,"error":a.waErr}}
func (a *App) waStatus(w http.ResponseWriter,r *http.Request){writeJSON(w,200,a.whatsappStatus())}
func (a *App) waQR(w http.ResponseWriter,r *http.Request){a.waMu.RLock();defer a.waMu.RUnlock();writeJSON(w,200,map[string]string{"qr":a.qr,"state":a.waState})}
func (a *App) startFollowupWorker() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for range t.C { a.runDueFollowups() }
}
func (a *App) runDueFollowups() {
	rows,err:=a.db.Query(`SELECT id,name,phone,product FROM leads WHERE follow_up_at<=NOW() AND followup_sent_at IS NULL AND whatsapp_opt_in=true AND opted_out=false AND status NOT IN ('Won','Lost') ORDER BY follow_up_at LIMIT 20`)
	if err!=nil{return}
	type item struct{id int64;name,phone,product string}
	var batch []item
	for rows.Next(){var x item;if rows.Scan(&x.id,&x.name,&x.phone,&x.product)==nil{batch=append(batch,x)}}
	rows.Close()
	for _,x:=range batch {
		var optedOut bool
		_ = a.db.QueryRow("SELECT opted_out FROM conversations WHERE phone=$1",normalizePhone(x.phone)).Scan(&optedOut)
		if optedOut { _,_=a.db.Exec("UPDATE leads SET opted_out=true WHERE id=$1",x.id); continue }
		a.waMu.RLock();client:=a.wa;a.waMu.RUnlock()
		if client==nil||!client.IsConnected(){return}
		jid,e:=types.ParseJID(normalizePhone(x.phone)+"@s.whatsapp.net");if e!=nil{continue}
		body:=fmt.Sprintf("Hello %s, just following up on your enquiry about %s. Would you like any help or more details? Reply STOP to opt out.",x.name,defaultString(x.product,"our products and services"))
		ctx,cancel:=context.WithTimeout(context.Background(),15*time.Second)
		_,e=client.SendMessage(ctx,jid,&waE2E.Message{Conversation:proto.String(body)});cancel()
		if e!=nil{log.Printf("scheduled follow-up for lead %d failed: %v",x.id,e);continue}
		_,_=a.db.Exec(`INSERT INTO conversations(phone,customer_name,last_message_at) VALUES($1,$2,NOW()) ON CONFLICT(phone) DO UPDATE SET last_message_at=NOW()`,normalizePhone(x.phone),x.name)
		_,_=a.db.Exec(`INSERT INTO messages(conversation_id,direction,body,status) SELECT id,'out',$2,'sent' FROM conversations WHERE phone=$1`,normalizePhone(x.phone),body)
		_,_=a.db.Exec("UPDATE leads SET followup_sent_at=NOW(),follow_up_at=NULL,updated_at=NOW() WHERE id=$1",x.id)
	}
}
func securityHeaders(next http.Handler)http.Handler{return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){w.Header().Set("X-Content-Type-Options","nosniff");w.Header().Set("X-Frame-Options","DENY");w.Header().Set("Referrer-Policy","strict-origin-when-cross-origin");if r.Method=="OPTIONS"{w.WriteHeader(204);return};next.ServeHTTP(w,r)})}
